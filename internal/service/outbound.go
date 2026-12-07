package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const encryptedSecretPrefix = "enc:v1:"

// NewOutboundHTTPClient builds an HTTP client enforcing destination IP validation
// on both initial connections and redirects. When allowPrivate is false, loopback,
// RFC1918 private, link-local, multicast, and unspecified IP targets are rejected.
func NewOutboundHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	var proxyFunc func(*http.Request) (*url.URL, error)
	if allowPrivate {
		proxyFunc = http.ProxyFromEnvironment
	}
	transport := &http.Transport{
		Proxy:                 proxyFunc,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if allowPrivate {
				return dialer.DialContext(ctx, network, addr)
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("outbound destination %q: %w", addr, err)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("outbound destination %q resolved to no addresses", host)
			}
			var allowedIP string
			for _, ipAddr := range ips {
				if isBlockedOutboundIP(ipAddr.IP) {
					return nil, fmt.Errorf("outbound destination %q resolves to blocked private/internal address", host)
				}
				if allowedIP == "" {
					allowedIP = ipAddr.IP.String()
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(allowedIP, port))
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if req.URL == nil || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
				return errors.New("redirect to unsupported URL scheme")
			}
			if !allowPrivate {
				if len(via) > 0 && via[0].URL != nil && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("refusing HTTPS to HTTP downgrade redirect")
				}
				if err := ValidateOutboundURL(req.URL.String(), false, false); err != nil {
					return err
				}
			}
			// Never forward Authorization headers across different hosts on redirect.
			if len(via) > 0 && via[0].URL != nil && !strings.EqualFold(via[0].URL.Host, req.URL.Host) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

// ValidateOutboundURL validates a webhook or push-mirror destination URL against
// scheme and (when allowPrivate is false) literal private/loopback IP rules.
func ValidateOutboundURL(raw string, requireHTTPS, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Host == "" {
		return fmt.Errorf("URL must include a host")
	}
	if requireHTTPS {
		if u.Scheme != "https" {
			return fmt.Errorf("HTTPS is required when sending credentials")
		}
	} else if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("URL must use https or http")
	}
	if allowPrivate {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("outbound destination host %q is not allowed", host)
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedOutboundIP(ip) {
		return fmt.Errorf("outbound destination IP %q is not allowed", host)
	}
	return nil
}

func isBlockedOutboundIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	// Block CGNAT (100.64.0.0/10) and cloud metadata (169.254.169.254 covered by link-local).
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return cgnat.Contains(addr)
}

// SecretBox encrypts and decrypts stored credentials (such as push-mirror tokens)
// using AES-256-GCM. Plaintext values stored prior to encryption remain readable
// for transparent backward compatibility.
type SecretBox struct {
	key []byte
}

func NewSecretBox(secret string) *SecretBox {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return nil
	}
	sum := sha256.Sum256([]byte("orchard-secretbox-v1:" + trimmed))
	return &SecretBox{key: sum[:]}
}

func (b *SecretBox) Encrypt(plaintext string) (string, error) {
	if plaintext == "" || b == nil || len(b.key) == 0 {
		return plaintext, nil
	}
	if strings.HasPrefix(plaintext, encryptedSecretPrefix) {
		return plaintext, nil
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encryptedSecretPrefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

func (b *SecretBox) Decrypt(stored string) (string, error) {
	if stored == "" || !strings.HasPrefix(stored, encryptedSecretPrefix) {
		return stored, nil
	}
	if b == nil || len(b.key) == 0 {
		return "", errors.New("mirror encryption key is not configured")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedSecretPrefix))
	if err != nil {
		return "", fmt.Errorf("decode encrypted secret: %w", err)
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("encrypted secret truncated")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt secret: %w", err)
	}
	return string(plain), nil
}

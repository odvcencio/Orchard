package api

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxAPIBodyBytes int64 = 2 << 20

	authRateLimitPerSec     = 5.0
	authRateLimitBurst      = 20.0
	apiRateLimitPerSec      = 80.0
	apiRateLimitBurst       = 160.0
	protocolRateLimitPerSec = 20.0
	protocolRateLimitBurst  = 40.0

	limiterBucketTTL       = 10 * time.Minute
	limiterCleanupInterval = time.Minute
)

var defaultForwardedForTrustedProxyCIDRs = []string{
	"127.0.0.1/32",
	"::1/128",
}

type clientIPResolver struct {
	trustedProxyNetworks []*net.IPNet
}

func newClientIPResolver(trustedProxyCIDRs []string) clientIPResolver {
	cidrs := make([]string, 0, len(defaultForwardedForTrustedProxyCIDRs)+len(trustedProxyCIDRs))
	cidrs = append(cidrs, defaultForwardedForTrustedProxyCIDRs...)
	cidrs = append(cidrs, trustedProxyCIDRs...)
	return clientIPResolver{
		trustedProxyNetworks: parseTrustedProxyCIDRs(cidrs),
	}
}

func parseTrustedProxyCIDRs(cidrs []string) []*net.IPNet {
	result := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if ip := net.ParseIP(value); ip != nil {
			bits := 128
			if v4 := ip.To4(); v4 != nil {
				ip = v4
				bits = 32
			}
			result = append(result, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, block, err := net.ParseCIDR(value)
		if err != nil {
			slog.Warn("invalid trusted proxy CIDR entry; ignoring", "cidr", value, "error", err)
			continue
		}
		result = append(result, block)
	}
	return result
}

type rateLimitBucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

type tokenBucketLimiter struct {
	mu          sync.Mutex
	ratePerSec  float64
	burst       float64
	buckets     map[string]rateLimitBucket
	lastCleanup time.Time
}

func newTokenBucketLimiter(ratePerSec, burst float64) *tokenBucketLimiter {
	return &tokenBucketLimiter{
		ratePerSec: ratePerSec,
		burst:      burst,
		buckets:    make(map[string]rateLimitBucket),
	}
}

func (l *tokenBucketLimiter) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.buckets[key]
	if b.lastRefill.IsZero() {
		b.tokens = l.burst
		b.lastRefill = now
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.ratePerSec
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.lastRefill = now
	}
	b.lastSeen = now
	allowed := b.tokens >= 1.0
	if allowed {
		b.tokens -= 1.0
	}
	l.buckets[key] = b

	if l.lastCleanup.IsZero() || now.Sub(l.lastCleanup) >= limiterCleanupInterval {
		for k, entry := range l.buckets {
			if now.Sub(entry.lastSeen) > limiterBucketTTL {
				delete(l.buckets, k)
			}
		}
		l.lastCleanup = now
	}
	remaining := int(math.Floor(b.tokens))
	if remaining < 0 {
		remaining = 0
	}
	return allowed, remaining
}

type requestRateLimiter struct {
	auth     *tokenBucketLimiter
	api      *tokenBucketLimiter
	protocol *tokenBucketLimiter
}

func newRequestRateLimiter() *requestRateLimiter {
	return &requestRateLimiter{
		auth:     newTokenBucketLimiter(authRateLimitPerSec, authRateLimitBurst),
		api:      newTokenBucketLimiter(apiRateLimitPerSec, apiRateLimitBurst),
		protocol: newTokenBucketLimiter(protocolRateLimitPerSec, protocolRateLimitBurst),
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Flush() {
	if flusher, ok := s.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter so http.ResponseController
// (including route read/write deadlines) works through request logging.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func generateRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(b[:])
}

func panicRecoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				slog.Error("panic recovered", "error", err, "path", r.URL.Path)
				http.Error(w, `{"error":"internal server error"}`, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func requestLoggingMiddleware(ipResolver clientIPResolver, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := generateRequestID()
		w.Header().Set("X-Request-ID", reqID)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request",
			"request_id", reqID,
			"method", r.Method,
			"path", r.URL.RequestURI(),
			"status", rec.status,
			"duration", time.Since(start),
			"ip", ipResolver.clientIPFromRequest(r),
		)
	})
}

func corsMiddleware(allowedOrigins []string, next http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	wildcard := false
	for _, origin := range allowedOrigins {
		o := strings.TrimSpace(origin)
		if o == "" {
			continue
		}
		if o == "*" {
			wildcard = true
			continue
		}
		allowed[o] = struct{}{}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/git/") || strings.HasPrefix(path, "/graft/") {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			switch {
			case wildcard:
				w.Header().Set("Access-Control-Allow-Origin", "*")
			case origin != "" && len(allowed) > 0:
				if _, ok := allowed[origin]; ok {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Credentials", "true")
					w.Header().Set("Vary", "Origin")
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requestRateLimitMiddleware(ipResolver clientIPResolver, limiter *requestRateLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limiter == nil || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		scope := ""
		switch {
		case strings.HasPrefix(path, "/api/v1/auth/"):
			scope = "auth"
		case strings.HasPrefix(path, "/api/v1/"):
			scope = "api"
		case strings.HasPrefix(path, "/git/"), strings.HasPrefix(path, "/graft/"):
			scope = "protocol"
		default:
			next.ServeHTTP(w, r)
			return
		}
		key := ipResolver.clientIPFromRequest(r)
		now := time.Now()
		allowed := true
		remaining := 0
		burst := 0
		switch scope {
		case "auth":
			burst = int(authRateLimitBurst)
			allowed, remaining = limiter.auth.allow(key, now)
		case "api":
			burst = int(apiRateLimitBurst)
			allowed, remaining = limiter.api.allow(key, now)
		case "protocol":
			burst = int(protocolRateLimitBurst)
			allowed, remaining = limiter.protocol.allow(key, now)
		}
		w.Header().Set("X-RateLimit-Limit", strconv.Itoa(burst))
		if !allowed {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("Retry-After", "1")
			http.Error(w, `{"error":"rate limit exceeded"}`, http.StatusTooManyRequests)
			return
		}
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		next.ServeHTTP(w, r)
	})
}

func (r clientIPResolver) clientIPFromRequest(req *http.Request) string {
	if r.trustXForwardedFor(req) {
		forwarded := strings.TrimSpace(req.Header.Get("X-Forwarded-For"))
		if forwarded != "" {
			// Walk right-to-left and pick the rightmost address not belonging to a trusted proxy,
			// preventing clients from spoofing the leftmost X-Forwarded-For entry.
			parts := strings.Split(forwarded, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				if candidate == "" {
					continue
				}
				ip := net.ParseIP(candidate)
				if ip == nil {
					continue
				}
				if !r.isTrustedProxyIP(ip) {
					return candidate
				}
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(req.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(req.RemoteAddr)
}

func (r clientIPResolver) isTrustedProxyIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, block := range r.trustedProxyNetworks {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

func (r clientIPResolver) trustXForwardedFor(req *http.Request) bool {
	host := strings.TrimSpace(req.RemoteAddr)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	return r.isTrustedProxyIP(net.ParseIP(host))
}

// auditIP extracts the client IP for audit log entries, using the same
// trusted-proxy-aware logic as the request logging middleware.
func (r clientIPResolver) auditIP(req *http.Request) string {
	return r.clientIPFromRequest(req)
}

func apiRouteBodyLimit(path string) int64 {
	// Release asset uploads allow up to 512 MiB (enforced again by release_handlers.go).
	if strings.HasSuffix(path, "/release-assets") || (strings.Contains(path, "/releases/") && strings.HasSuffix(path, "/assets")) {
		return 512 << 20
	}
	// Runner artifact & log uploads have dedicated handler limits in runner_handlers.go.
	if strings.Contains(path, "/actions/runs/") && strings.HasSuffix(path, "/artifacts") {
		return 64 << 20
	}
	if strings.Contains(path, "/actions/runs/") && strings.HasSuffix(path, "/log") {
		return 16 << 20
	}
	// Web commits allow up to 50 MiB (enforced again by edit_handlers.go).
	if strings.HasSuffix(path, "/commits") {
		return 50 << 20
	}
	return maxAPIBodyBytes
}

func requestBodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
		default:
			next.ServeHTTP(w, r)
			return
		}
		limit := apiRouteBodyLimit(r.URL.Path)
		if r.ContentLength > limit {
			http.Error(w, `{"error":"request body too large"}`, http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrfOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		// Only guard cookie-authenticated browser mutations (skip bearer/basic API clients).
		if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
			next.ServeHTTP(w, r)
			return
		}
		sessionCookie, err := r.Cookie("orchard_session")
		if err != nil || strings.TrimSpace(sessionCookie.Value) == "" {
			next.ServeHTTP(w, r)
			return
		}
		if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite == "cross-site" {
			jsonError(w, "cross-site request blocked", http.StatusForbidden)
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if !s.isAllowedSameOrigin(r, origin) {
				jsonError(w, "cross-origin request blocked", http.StatusForbidden)
				return
			}
		} else if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
			if refURL, err := url.Parse(referer); err == nil && refURL.Scheme != "" && refURL.Host != "" {
				if !s.isAllowedSameOrigin(r, refURL.Scheme+"://"+refURL.Host) {
					jsonError(w, "cross-origin request blocked", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isAllowedSameOrigin(r *http.Request, origin string) bool {
	originURL, err := url.Parse(origin)
	if err != nil || originURL.Host == "" {
		return false
	}
	if r.Host != "" && strings.EqualFold(originURL.Host, r.Host) {
		return true
	}
	if baseURL, err := url.Parse(s.baseURL); err == nil && baseURL.Host != "" && strings.EqualFold(originURL.Host, baseURL.Host) {
		return true
	}
	for _, allowed := range s.corsAllowedOrigins {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(allowed), "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}

func (s *Server) securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Apply route-aware transfer deadlines so large Git/Graft pushes and
		// clones are not severed by a short global HTTP timeout while normal
		// REST/UI routes remain bounded.
		rc := http.NewResponseController(w)
		now := time.Now()
		switch {
		case strings.HasPrefix(r.URL.Path, "/git/"),
			strings.HasPrefix(r.URL.Path, "/graft/"),
			strings.HasSuffix(r.URL.Path, "/release-assets"),
			(strings.Contains(r.URL.Path, "/actions/runs/") && (strings.HasSuffix(r.URL.Path, "/artifacts") || strings.HasSuffix(r.URL.Path, "/log"))):
			_ = rc.SetReadDeadline(now.Add(15 * time.Minute))
			_ = rc.SetWriteDeadline(now.Add(15 * time.Minute))
		case strings.HasSuffix(r.URL.Path, "/events"):
			// Long-lived SSE streams must not set a short read/write deadline or
			// net/http's background close detector will cancel the stream context.
			_ = rc.SetReadDeadline(time.Time{})
			_ = rc.SetWriteDeadline(time.Time{})
		default:
			_ = rc.SetReadDeadline(now.Add(2 * time.Minute))
			_ = rc.SetWriteDeadline(now.Add(2 * time.Minute))
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-XSS-Protection", "1; mode=block")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if r.TLS != nil && r.TLS.CurveID == tls.X25519MLKEM768 {
			w.Header().Set("X-Orchard-PQC-KEM", "X25519MLKEM768")
		}
		w.Header().Set("X-Orchard-PQC-Sig", "hybrid-ed25519-mldsa65")
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		}
		next.ServeHTTP(w, r)
	})
}

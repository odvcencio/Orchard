package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/gosxui"
	"github.com/odvcencio/orchard/internal/models"
)

const (
	oauthStateCookieName = "orchard_oauth_state"
	oauthStateTTL        = 10 * time.Minute
)

type oauthProviderConfig struct {
	ID           string
	Name         string
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	Issuer       string
	Scopes       []string

	discoveryMu   sync.Mutex
	discovered    bool
	discoveredExp time.Time
}

type oauthStatePayload struct {
	Provider     string `json:"p"`
	Issuer       string `json:"i,omitempty"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	ReturnTo     string `json:"r"`
	Mode         string `json:"m"` // "login" or "link"
	UserID       int64  `json:"u,omitempty"`
	SessionID    string `json:"s,omitempty"`
	TenantID     string `json:"t,omitempty"`
	ExpiresAt    int64  `json:"e"`
}

type oauthUserInfo struct {
	ProviderUserID string
	Username       string
	Email          string
	EmailVerified  bool
}

var (
	fallbackOAuthSecretOnce sync.Once
	fallbackOAuthSecret     []byte
	oauthUsernameCleanRe    = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	oauthNonceMu            sync.Mutex
	consumedOAuthNonces     = make(map[string]int64)
)

func consumeOAuthNonce(nonce string, expiresAt int64) bool {
	now := time.Now().Unix()
	oauthNonceMu.Lock()
	defer oauthNonceMu.Unlock()
	for k, exp := range consumedOAuthNonces {
		if exp < now {
			delete(consumedOAuthNonces, k)
		}
	}
	if _, used := consumedOAuthNonces[nonce]; used {
		return false
	}
	consumedOAuthNonces[nonce] = expiresAt
	return true
}

func oauthIdentityProviderKey(providerID string, p *oauthProviderConfig) string {
	if providerID == "oidc" && p != nil && strings.TrimSpace(p.Issuer) != "" {
		return "oidc:" + strings.TrimRight(strings.TrimSpace(p.Issuer), "/")
	}
	return providerID
}

func (s *Server) oauthSigningKey() []byte {
	if secret := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_STATE_SECRET")); secret != "" {
		sum := sha256.Sum256([]byte("orchard-oauth:" + secret))
		return sum[:]
	}
	if secret := strings.TrimSpace(os.Getenv("ORCHARD_JWT_SECRET")); secret != "" {
		sum := sha256.Sum256([]byte("orchard-oauth:" + secret))
		return sum[:]
	}
	fallbackOAuthSecretOnce.Do(func() {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		fallbackOAuthSecret = b
	})
	return fallbackOAuthSecret
}

func loadOAuthProvidersFromEnv() map[string]*oauthProviderConfig {
	out := make(map[string]*oauthProviderConfig)

	if id, sec := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GITHUB_CLIENT_ID")), strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GITHUB_CLIENT_SECRET")); id != "" && sec != "" {
		out["github"] = &oauthProviderConfig{
			ID:           "github",
			Name:         "GitHub",
			ClientID:     id,
			ClientSecret: sec,
			AuthURL:      "https://github.com/login/oauth/authorize",
			TokenURL:     "https://github.com/login/oauth/access_token",
			UserInfoURL:  "https://api.github.com/user",
			Scopes:       []string{"read:user", "user:email"},
		}
	}

	if id, sec := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GOOGLE_CLIENT_ID")), strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GOOGLE_CLIENT_SECRET")); id != "" && sec != "" {
		out["google"] = &oauthProviderConfig{
			ID:           "google",
			Name:         "Google",
			ClientID:     id,
			ClientSecret: sec,
			AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:     "https://oauth2.googleapis.com/token",
			UserInfoURL:  "https://openidconnect.googleapis.com/v1/userinfo",
			Scopes:       []string{"openid", "email", "profile"},
		}
	}

	if id, sec := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GITLAB_CLIENT_ID")), strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GITLAB_CLIENT_SECRET")); id != "" && sec != "" {
		base := strings.TrimRight(strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_GITLAB_BASE_URL")), "/")
		if base == "" {
			base = "https://gitlab.com"
		}
		out["gitlab"] = &oauthProviderConfig{
			ID:           "gitlab",
			Name:         "GitLab",
			ClientID:     id,
			ClientSecret: sec,
			AuthURL:      base + "/oauth/authorize",
			TokenURL:     base + "/oauth/token",
			UserInfoURL:  base + "/oauth/userinfo",
			Scopes:       []string{"openid", "read_user", "email", "profile"},
		}
	}

	if issuer, id, sec := strings.TrimRight(strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_ISSUER")), "/"),
		strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_CLIENT_ID")),
		strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_CLIENT_SECRET")); issuer != "" && id != "" && sec != "" {
		name := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_NAME"))
		if name == "" {
			name = "SSO"
		}
		scopes := []string{"openid", "profile", "email"}
		if raw := strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_SCOPES")); raw != "" {
			scopes = strings.Fields(raw)
		}
		out["oidc"] = &oauthProviderConfig{
			ID:           "oidc",
			Name:         name,
			ClientID:     id,
			ClientSecret: sec,
			Issuer:       issuer,
			AuthURL:      strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_AUTH_URL")),
			TokenURL:     strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_TOKEN_URL")),
			UserInfoURL:  strings.TrimSpace(os.Getenv("ORCHARD_OAUTH_OIDC_USERINFO_URL")),
			Scopes:       scopes,
		}
	}

	return out
}

func (s *Server) listOAuthProviderInfos() []gosxui.OAuthProviderInfo {
	if len(s.oauthProviders) == 0 {
		return nil
	}
	order := map[string]int{"github": 0, "google": 1, "gitlab": 2, "oidc": 3}
	infos := make([]gosxui.OAuthProviderInfo, 0, len(s.oauthProviders))
	for _, p := range s.oauthProviders {
		infos = append(infos, gosxui.OAuthProviderInfo{
			ID:      p.ID,
			Name:    p.Name,
			AuthURL: "/api/v1/auth/oauth/" + p.ID + "/start",
		})
	}
	sort.Slice(infos, func(i, j int) bool {
		oi, okI := order[infos[i].ID]
		oj, okJ := order[infos[j].ID]
		if okI && okJ && oi != oj {
			return oi < oj
		}
		return infos[i].ID < infos[j].ID
	})
	return infos
}

func (p *oauthProviderConfig) resolveEndpoints(ctx context.Context, client *http.Client) (authURL, tokenURL, userInfoURL string, err error) {
	p.discoveryMu.Lock()
	defer p.discoveryMu.Unlock()
	if p.AuthURL != "" && p.TokenURL != "" && p.UserInfoURL != "" {
		return p.AuthURL, p.TokenURL, p.UserInfoURL, nil
	}
	if p.Issuer == "" {
		return "", "", "", fmt.Errorf("oauth provider %s missing endpoints", p.ID)
	}
	if p.discovered && time.Now().Before(p.discoveredExp) {
		return p.AuthURL, p.TokenURL, p.UserInfoURL, nil
	}
	discURL := strings.TrimRight(p.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", fmt.Errorf("oidc discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("oidc discovery returned HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		UserInfoEndpoint      string `json:"userinfo_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return "", "", "", fmt.Errorf("parse oidc discovery: %w", err)
	}
	if doc.Issuer != "" && strings.TrimRight(doc.Issuer, "/") != strings.TrimRight(p.Issuer, "/") {
		return "", "", "", fmt.Errorf("oidc discovery issuer mismatch: got %q want %q", doc.Issuer, p.Issuer)
	}
	if p.AuthURL == "" {
		p.AuthURL = doc.AuthorizationEndpoint
	}
	if p.TokenURL == "" {
		p.TokenURL = doc.TokenEndpoint
	}
	if p.UserInfoURL == "" {
		p.UserInfoURL = doc.UserInfoEndpoint
	}
	if p.AuthURL == "" || p.TokenURL == "" || p.UserInfoURL == "" {
		return "", "", "", fmt.Errorf("oidc discovery incomplete for %s", p.Issuer)
	}
	p.discovered = true
	p.discoveredExp = time.Now().Add(1 * time.Hour)
	return p.AuthURL, p.TokenURL, p.UserInfoURL, nil
}

func (s *Server) signOAuthPayload(payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.oauthSigningKey())
	mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

func (s *Server) verifyOAuthPayload(token string, out any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return errors.New("malformed signed token")
	}
	mac := hmac.New(sha256.New, s.oauthSigningKey())
	mac.Write([]byte(parts[0]))
	expected := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expected, got) {
		return errors.New("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("invalid token payload")
	}
	return json.Unmarshal(raw, out)
}

func sanitizeReturnTo(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\r\n\\") {
		return "/dashboard"
	}
	return raw
}

func (s *Server) oauthCallbackURL(r *http.Request, providerID string) string {
	base := strings.TrimRight(strings.TrimSpace(s.baseURL), "/")
	if base == "" {
		scheme := "https"
		if r.TLS == nil && strings.ToLower(r.Header.Get("X-Forwarded-Proto")) != "https" {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/api/v1/auth/oauth/" + providerID + "/callback"
}

func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	providerID := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	p, ok := s.oauthProviders[providerID]
	if !ok {
		http.Redirect(w, r, "/login?oauth_error="+url.QueryEscape("OAuth provider is not configured"), http.StatusFound)
		return
	}

	httpClient := &http.Client{Timeout: 12 * time.Second}
	authEndpoint, _, _, err := p.resolveEndpoints(r.Context(), httpClient)
	if err != nil {
		slog.Error("oauth resolve endpoints", "provider", providerID, "error", err)
		http.Redirect(w, r, "/login?oauth_error="+url.QueryEscape("OAuth provider unavailable"), http.StatusFound)
		return
	}

	mode := "login"
	var linkUserID int64
	var linkSessionID string
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mode")), "link") {
		claims := auth.GetClaims(r.Context())
		if claims != nil && claims.IsAgent() {
			jsonError(w, "agent tokens cannot link OAuth identities", http.StatusForbidden)
			return
		}
		if claims == nil || claims.UserID <= 0 || strings.TrimSpace(claims.SessionID) == "" {
			http.Redirect(w, r, "/login?returnTo=/settings", http.StatusFound)
			return
		}
		mode = "link"
		linkUserID = claims.UserID
		linkSessionID = claims.SessionID
	}

	nonce, err := randomToken(24)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	verifier, err := randomToken(32)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	challengeSum := sha256.Sum256([]byte(verifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	tenantID, _ := database.TenantIDFromContext(r.Context())
	stateObj := oauthStatePayload{
		Provider:     providerID,
		Issuer:       oauthIdentityProviderKey(providerID, p),
		Nonce:        nonce,
		CodeVerifier: verifier,
		ReturnTo:     sanitizeReturnTo(r.URL.Query().Get("returnTo")),
		Mode:         mode,
		UserID:       linkUserID,
		SessionID:    linkSessionID,
		TenantID:     tenantID,
		ExpiresAt:    time.Now().Add(oauthStateTTL).UTC().Unix(),
	}
	signedState, err := s.signOAuthPayload(stateObj)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	isSecure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || strings.HasPrefix(s.baseURL, "https://")
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookieName,
		Value:    signedState,
		Path:     "/api/v1/auth/oauth/",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oauthStateTTL.Seconds()),
	})

	u, err := url.Parse(authEndpoint)
	if err != nil {
		http.Redirect(w, r, "/login?oauth_error="+url.QueryEscape("Invalid OAuth authorization URL"), http.StatusFound)
		return
	}
	q := u.Query()
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", s.oauthCallbackURL(r, providerID))
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(p.Scopes, " "))
	q.Set("state", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	providerID := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	redirectErr := func(msg string) {
		http.Redirect(w, r, "/login?oauth_error="+url.QueryEscape(msg), http.StatusFound)
	}

	p, ok := s.oauthProviders[providerID]
	if !ok {
		redirectErr("OAuth provider is not configured")
		return
	}
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = errParam
		}
		redirectErr("Sign-in cancelled: " + desc)
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	stateNonce := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || stateNonce == "" {
		redirectErr("Missing OAuth authorization code or state")
		return
	}

	cookie, err := r.Cookie(oauthStateCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		redirectErr("OAuth session expired — please try again")
		return
	}
	// Clear one-time state cookie immediately.
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookieName,
		Value:    "",
		Path:     "/api/v1/auth/oauth/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	var stateObj oauthStatePayload
	if err := s.verifyOAuthPayload(cookie.Value, &stateObj); err != nil {
		redirectErr("Invalid OAuth state")
		return
	}
	if stateObj.Provider != providerID || !hmac.Equal([]byte(stateObj.Nonce), []byte(stateNonce)) || time.Now().Unix() > stateObj.ExpiresAt {
		redirectErr("OAuth state mismatch or expired")
		return
	}
	identityProvider := oauthIdentityProviderKey(providerID, p)
	reqTenantID, _ := database.TenantIDFromContext(r.Context())
	if stateObj.Issuer != "" && stateObj.Issuer != identityProvider {
		redirectErr("OAuth issuer mismatch")
		return
	}
	if stateObj.TenantID != reqTenantID {
		redirectErr("OAuth tenant mismatch")
		return
	}
	if !consumeOAuthNonce(stateObj.Nonce, stateObj.ExpiresAt) {
		redirectErr("OAuth state already used")
		return
	}

	// Verify live human session BEFORE exchanging tokens when linking an identity.
	if stateObj.Mode == "link" {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.IsAgent() || claims.UserID <= 0 ||
			claims.UserID != stateObj.UserID ||
			strings.TrimSpace(stateObj.SessionID) == "" ||
			claims.SessionID != stateObj.SessionID {
			http.Redirect(w, r, "/settings?oauth_error="+url.QueryEscape("Your sign-in session changed — please try linking again"), http.StatusFound)
			return
		}
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	_, tokenEndpoint, userInfoEndpoint, err := p.resolveEndpoints(r.Context(), httpClient)
	if err != nil {
		slog.Error("oauth callback resolve endpoints", "provider", providerID, "error", err)
		redirectErr("OAuth provider configuration error")
		return
	}

	accessToken, err := exchangeOAuthCode(r.Context(), httpClient, p, tokenEndpoint, code, stateObj.CodeVerifier, s.oauthCallbackURL(r, providerID))
	if err != nil {
		slog.Error("oauth token exchange failed", "provider", providerID, "error", err)
		redirectErr("Failed to verify sign-in with " + p.Name)
		return
	}

	info, err := fetchOAuthUserInfo(r.Context(), httpClient, providerID, userInfoEndpoint, accessToken)
	if err != nil || strings.TrimSpace(info.ProviderUserID) == "" {
		slog.Error("oauth userinfo failed", "provider", providerID, "error", err)
		redirectErr("Could not retrieve profile from " + p.Name)
		return
	}

	ctx := r.Context()

	// Explicit link mode from /settings
	if stateObj.Mode == "link" && stateObj.UserID > 0 {
		existing, err := s.db.GetOAuthIdentity(ctx, identityProvider, info.ProviderUserID)
		if err == nil && existing != nil && existing.UserID != stateObj.UserID {
			http.Redirect(w, r, "/settings?oauth_error="+url.QueryEscape("That "+p.Name+" account is already linked to another user"), http.StatusFound)
			return
		}
		if err := s.db.UpsertOAuthIdentity(ctx, &models.OAuthIdentity{
			UserID:           stateObj.UserID,
			Provider:         identityProvider,
			ProviderUserID:   info.ProviderUserID,
			ProviderUsername: info.Username,
			Email:            info.Email,
		}); err != nil {
			http.Redirect(w, r, "/settings?oauth_error="+url.QueryEscape("Failed to link "+p.Name), http.StatusFound)
			return
		}
		http.Redirect(w, r, "/settings?oauth_linked="+url.QueryEscape(providerID), http.StatusFound)
		return
	}

	// Sign-in / Auto-link / Auto-provision flow
	var user *models.User
	if ident, err := s.db.GetOAuthIdentity(ctx, identityProvider, info.ProviderUserID); err == nil && ident != nil {
		user, err = s.db.GetUserByID(ctx, ident.UserID)
		if err != nil {
			redirectErr("Linked account not found")
			return
		}
		if err := s.db.UpsertOAuthIdentity(ctx, &models.OAuthIdentity{
			UserID:           user.ID,
			Provider:         identityProvider,
			ProviderUserID:   info.ProviderUserID,
			ProviderUsername: info.Username,
			Email:            info.Email,
		}); err != nil {
			slog.Error("oauth refresh identity failed", "provider", identityProvider, "error", err)
			redirectErr("Failed to update linked account")
			return
		}
	} else {
		emailNorm := strings.TrimSpace(strings.ToLower(info.Email))
		if emailNorm != "" && info.EmailVerified {
			if existing, err := s.db.GetUserByEmail(ctx, emailNorm); err == nil && existing != nil {
				// Prevent silent OAuth account takeover onto an unverified account or
				// an account that already has password/passkey credentials: require the
				// user to sign in and explicitly link the OAuth provider in /settings.
				hasPasskey, passkeyErr := s.db.HasWebAuthnCredential(ctx, existing.ID)
				if passkeyErr != nil {
					slog.Error("oauth check passkey failed", "provider", identityProvider, "user_id", existing.ID, "error", passkeyErr)
					redirectErr("Unable to verify existing account credentials")
					return
				}
				if !existing.EmailVerified || strings.TrimSpace(existing.PasswordHash) != "" || hasPasskey {
					redirectErr("An account with that email already exists — sign in and link " + p.Name + " from Settings")
					return
				}
				user = existing
			}
		}
		if user == nil {
			if emailNorm == "" {
				redirectErr(p.Name + " did not return an email address for your account")
				return
			}
			username := s.allocateUniqueOAuthUsername(ctx, info.Username, emailNorm)
			now := time.Now().UTC()
			var verifiedAt *time.Time
			if info.EmailVerified {
				verifiedAt = &now
			}
			user = &models.User{
				Username:        username,
				Email:           emailNorm,
				EmailVerified:   info.EmailVerified,
				EmailVerifiedAt: verifiedAt,
			}
			if err := s.db.CreateUser(ctx, user); err != nil {
				slog.Error("oauth create user failed", "provider", identityProvider, "error", err)
				redirectErr("Failed to create account from " + p.Name)
				return
			}
		}
		if info.EmailVerified && !user.EmailVerified {
			if err := s.db.MarkEmailVerified(ctx, user.ID); err != nil {
				slog.Error("oauth mark email verified failed", "provider", identityProvider, "user_id", user.ID, "error", err)
			} else {
				now := time.Now().UTC()
				user.EmailVerified = true
				user.EmailVerifiedAt = &now
			}
		}
		if err := s.db.UpsertOAuthIdentity(ctx, &models.OAuthIdentity{
			UserID:           user.ID,
			Provider:         identityProvider,
			ProviderUserID:   info.ProviderUserID,
			ProviderUsername: info.Username,
			Email:            emailNorm,
		}); err != nil {
			slog.Error("oauth link identity failed", "provider", identityProvider, "error", err)
			redirectErr("Failed to persist linked identity")
			return
		}
	}

	jwtToken, err := s.issueUserSessionToken(ctx, user)
	if err != nil {
		redirectErr("Failed to create session")
		return
	}

	slog.Info("audit",
		"event", "auth_login_oauth",
		"provider", providerID,
		"user_id", user.ID,
		"username", user.Username,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	setSessionCookie(w, jwtToken, int(userSessionTTL.Seconds()))
	http.Redirect(w, r, sanitizeReturnTo(stateObj.ReturnTo), http.StatusFound)
}

func (s *Server) allocateUniqueOAuthUsername(ctx context.Context, preferred, email string) string {
	base := strings.TrimSpace(preferred)
	if base == "" && strings.Contains(email, "@") {
		base = strings.SplitN(email, "@", 2)[0]
	}
	base = strings.ToLower(oauthUsernameCleanRe.ReplaceAllString(base, "-"))
	base = strings.Trim(base, "-_")
	if len(base) < 2 {
		base = "user"
	}
	if len(base) > 28 {
		base = base[:28]
	}
	candidate := base
	for i := 0; i < 20; i++ {
		if _, err := s.db.GetUserByUsername(ctx, candidate); errors.Is(err, sql.ErrNoRows) {
			return candidate
		}
		suffix, _ := randomToken(3)
		suffix = strings.ToLower(oauthUsernameCleanRe.ReplaceAllString(suffix, ""))
		if suffix == "" {
			suffix = strconv.Itoa(i + 2)
		}
		candidate = base + "-" + suffix
	}
	return base + "-" + strconv.FormatInt(time.Now().Unix()%100000, 10)
}

func exchangeOAuthCode(ctx context.Context, client *http.Client, p *oauthProviderConfig, tokenURL, code, verifier, redirectURI string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {p.ClientID},
		"client_secret": {p.ClientSecret},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", err
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("empty access_token (%s)", tok.Error)
	}
	return tok.AccessToken, nil
}

func fetchOAuthUserInfo(ctx context.Context, client *http.Client, providerID, userInfoURL, accessToken string) (oauthUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return oauthUserInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Orchard-OAuth")
	resp, err := client.Do(req)
	if err != nil {
		return oauthUserInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oauthUserInfo{}, fmt.Errorf("userinfo HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw); err != nil {
		return oauthUserInfo{}, err
	}

	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k]; ok && v != nil {
				switch tv := v.(type) {
				case string:
					if s := strings.TrimSpace(tv); s != "" {
						return s
					}
				case float64:
					return strconv.FormatInt(int64(tv), 10)
				}
			}
		}
		return ""
	}
	boolField := func(key string) bool {
		if v, ok := raw[key].(bool); ok {
			return v
		}
		return false
	}

	info := oauthUserInfo{
		ProviderUserID: strField("sub", "id"),
		Username:       strField("login", "preferred_username", "nickname", "name"),
		Email:          strings.ToLower(strField("email")),
		EmailVerified:  boolField("email_verified"),
	}

	// GitHub hides private emails on /user; fetch /user/emails for verified primary email.
	if providerID == "github" && (info.Email == "" || !info.EmailVerified) {
		emReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/emails", nil)
		if err == nil {
			emReq.Header.Set("Authorization", "Bearer "+accessToken)
			emReq.Header.Set("Accept", "application/vnd.github+json")
			emReq.Header.Set("User-Agent", "Orchard-OAuth")
			if emResp, err := client.Do(emReq); err == nil {
				defer emResp.Body.Close()
				if emResp.StatusCode == http.StatusOK {
					var emails []struct {
						Email    string `json:"email"`
						Primary  bool   `json:"primary"`
						Verified bool   `json:"verified"`
					}
					if json.NewDecoder(io.LimitReader(emResp.Body, 1<<20)).Decode(&emails) == nil {
						for _, em := range emails {
							if em.Primary && em.Verified {
								info.Email = strings.ToLower(strings.TrimSpace(em.Email))
								info.EmailVerified = true
								break
							}
						}
						if info.Email == "" {
							for _, em := range emails {
								if em.Verified {
									info.Email = strings.ToLower(strings.TrimSpace(em.Email))
									info.EmailVerified = true
									break
								}
							}
						}
					}
				}
			}
		}
	}
	return info, nil
}

func (s *Server) handleListOAuthIdentities(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	identities, err := s.db.ListOAuthIdentities(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if identities == nil {
		identities = []models.OAuthIdentity{}
	}
	jsonResponse(w, http.StatusOK, identities)
}

func (s *Server) handleDeleteOAuthIdentity(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if provider == "" {
		jsonError(w, "provider is required", http.StatusBadRequest)
		return
	}
	if err := s.db.DeleteOAuthIdentity(r.Context(), claims.UserID, provider); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

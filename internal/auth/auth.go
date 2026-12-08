package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrTokenExpired       = errors.New("token expired")
	ErrInvalidToken       = errors.New("invalid token")
)

type Claims struct {
	UserID         int64  `json:"user_id"`
	Username       string `json:"username"`
	SessionID      string `json:"session_id,omitempty"`
	AgentTokenHash string `json:"agent_token_hash,omitempty"`
	AgentName      string `json:"agent_name,omitempty"`
	AgentType      string `json:"agent_type,omitempty"`
	AgentScopes    string `json:"agent_scopes,omitempty"`
	AgentRepoID    *int64 `json:"agent_repo_id,omitempty"`
	jwt.RegisteredClaims
}

// IsAgent returns true if the request was authenticated with an agent token.
func (c *Claims) IsAgent() bool {
	return c != nil && c.AgentName != ""
}

// HasScope returns true if the agent has the given scope (or wildcard).
func (c *Claims) HasScope(scope string) bool {
	if c == nil || c.AgentScopes == "" {
		return false
	}
	return c.AgentScopes == "*" || c.AgentScopes == scope
}

// IsRepoScoped returns true if the agent token is scoped to a specific repo.
func (c *Claims) IsRepoScoped() bool {
	return c != nil && c.AgentRepoID != nil
}

// CanAccessRepo returns true if the agent can access the given repo.
// Account-wide tokens can access any repo. Repo-scoped tokens only their target repo.
func (c *Claims) CanAccessRepo(repoID int64) bool {
	if c == nil {
		return false
	}
	if c.AgentRepoID == nil {
		return true // account-wide token
	}
	return *c.AgentRepoID == repoID
}

type Service struct {
	secret   []byte
	duration time.Duration
}

func NewService(secret string, duration time.Duration) *Service {
	return &Service{
		secret:   []byte(secret),
		duration: duration,
	}
}

func (s *Service) HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func (s *Service) CheckPassword(hash, password string) error {
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return ErrInvalidCredentials
	}
	return nil
}

func (s *Service) GenerateToken(userID int64, username string) (string, error) {
	return s.GenerateSessionToken(userID, username, "")
}

func (s *Service) GenerateSessionToken(userID int64, username, sessionID string) (string, error) {
	now := time.Now()
	claims := &Claims{
		UserID:    userID,
		Username:  username,
		SessionID: sessionID,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.duration)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

func (s *Service) ValidateToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		return s.secret, nil
	})
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrTokenExpired
		}
		return nil, ErrInvalidToken
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// tokenTTL is how long an issued session token stays valid.
const tokenTTL = 7 * 24 * time.Hour

// TokenManager issues and validates stateless JWT session tokens.
type TokenManager struct {
	secret []byte
}

// NewTokenManager builds a TokenManager. If secret is empty a random one is
// generated, meaning sessions reset on restart — fine for dev, but set
// UNIDISK_JWT_SECRET in production to keep users logged in across restarts.
func NewTokenManager(secret string) (*TokenManager, error) {
	if secret == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("generate jwt secret: %w", err)
		}
		secret = hex.EncodeToString(b)
	}
	return &TokenManager{secret: []byte(secret)}, nil
}

// Issue creates a signed token carrying the user id as subject.
func (m *TokenManager) Issue(userID int64) (string, error) {
	claims := jwt.RegisteredClaims{
		Subject:   fmt.Sprintf("%d", userID),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(tokenTTL)),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString(m.secret)
}

// stateClaims are the claims of an OAuth state token. AccountID is set when
// the flow re-authorizes an existing account instead of adding a new one.
type stateClaims struct {
	jwt.RegisteredClaims
	AccountID int64 `json:"acct,omitempty"`
}

// IssueState mints a short-lived token (10 min) used as the OAuth `state`
// parameter. It binds the connecting user — and, for a reconnect, the target
// account — to the round-trip, so the unauthenticated provider callback knows
// what to do. accountID is 0 when connecting a new account.
func (m *TokenManager) IssueState(userID, accountID int64) (string, error) {
	claims := stateClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   fmt.Sprintf("%d", userID),
			Audience:  jwt.ClaimStrings{"oauth-state"},
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
		AccountID: accountID,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString(m.secret)
}

// ValidateState parses an OAuth state token and returns its user id and target
// account id (0 = new account). It requires the oauth-state audience so a
// normal session token can't be replayed here.
func (m *TokenManager) ValidateState(tokenStr string) (userID, accountID int64, err error) {
	claims := &stateClaims{}
	_, err = jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return m.secret, nil
	}, jwt.WithAudience("oauth-state"))
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(claims.Subject, "%d", &userID); err != nil {
		return 0, 0, fmt.Errorf("invalid subject: %w", err)
	}
	return userID, claims.AccountID, nil
}

// streamTTL is how long a player can use an address: a long film, paused for a
// while.
const streamTTL = 6 * time.Hour

type streamClaims struct {
	jwt.RegisteredClaims
	FileID int64 `json:"file"`
}

// SignLink vouches until then that a visitor knew the password of a public link.
// Changing the password makes it worthless.
func (m *TokenManager) SignLink(linkID int64, passwordHash string, until time.Time) string {
	exp := strconv.FormatInt(until.Unix(), 10)
	return exp + "." + m.Fingerprint("link", strconv.FormatInt(linkID, 10), passwordHash, exp)
}

// CheckLink reports whether SignLink made this, and it's still good.
func (m *TokenManager) CheckLink(signed string, linkID int64, passwordHash string) bool {
	exp, _, _ := strings.Cut(signed, ".")
	until, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && time.Now().Unix() < until &&
		hmac.Equal([]byte(signed), []byte(m.SignLink(linkID, passwordHash, time.Unix(until, 0))))
}

// Fingerprint is a keyed hash: without the server's secret, nobody can tell what
// it's of, nor try out what it could be.
func (m *TokenManager) Fingerprint(parts ...string) string {
	h := hmac.New(sha256.New, m.secret)
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// zipTTL is how long a browser has to start downloading a folder.
const zipTTL = 10 * time.Minute

// IssueStream mints a token that lets a video or audio player load one file on
// behalf of a user.
func (m *TokenManager) IssueStream(userID, fileID int64) (token string, expires time.Time, err error) {
	return m.issueFor("stream", streamTTL, userID, fileID)
}

// ValidateStream parses a token of IssueStream, and no other kind.
func (m *TokenManager) ValidateStream(token string) (userID, fileID int64, err error) {
	return m.validateFor("stream", token)
}

// IssueZip mints a token that lets a browser download one folder on behalf of a
// user.
func (m *TokenManager) IssueZip(userID, folderID int64) (token string, expires time.Time, err error) {
	return m.issueFor("zip", zipTTL, userID, folderID)
}

// ValidateZip parses a token of IssueZip, and no other kind.
func (m *TokenManager) ValidateZip(token string) (userID, folderID int64, err error) {
	return m.validateFor("zip", token)
}

func (m *TokenManager) issueFor(use string, ttl time.Duration, userID, fileID int64) (token string, expires time.Time, err error) {
	expires = time.Now().Add(ttl).Truncate(time.Second)
	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, streamClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   fmt.Sprintf("%d", userID),
			Audience:  jwt.ClaimStrings{use},
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
		FileID: fileID,
	}).SignedString(m.secret)
	return token, expires, err
}

func (m *TokenManager) validateFor(use, token string) (userID, fileID int64, err error) {
	claims := &streamClaims{}
	_, err = jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return m.secret, nil },
		jwt.WithAudience(use), jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(claims.Subject, "%d", &userID); err != nil {
		return 0, 0, fmt.Errorf("invalid subject: %w", err)
	}
	return userID, claims.FileID, nil
}

// Validate parses a session token and returns the user id it was issued for.
//
// Session tokens carry no audience. Any token that does (e.g. an OAuth state
// token, which travels through the provider's redirect URL) is rejected, so a
// leaked state token can never be replayed as a login session.
func (m *TokenManager) Validate(tokenStr string) (int64, error) {
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return m.secret, nil
	})
	if err != nil {
		return 0, err
	}
	if len(claims.Audience) > 0 {
		return 0, fmt.Errorf("not a session token")
	}
	var id int64
	if _, err := fmt.Sscanf(claims.Subject, "%d", &id); err != nil {
		return 0, fmt.Errorf("invalid subject: %w", err)
	}
	return id, nil
}

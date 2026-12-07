package api_test

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/api"
)

func TestPQCPostureAndKeygenEndpoints(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1a. Reverse-proxy mode (TLSEnabled=false) does not falsely claim Orchard-terminated PQC TLS.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/pqc", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/v1/security/pqc, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Orchard-PQC-KEM"); got != "" {
		t.Fatalf("expected empty X-Orchard-PQC-KEM when TLS is delegated to proxy, got %q", got)
	}
	var posture map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &posture); err != nil {
		t.Fatalf("decode posture: %v", err)
	}
	if posture["tls_termination"] != "reverse-proxy" || posture["tls_kem"] != "delegated-to-proxy" || posture["commit_signing_algorithm"] != pqc.HybridAlgorithm {
		t.Fatalf("unexpected reverse-proxy posture payload: %+v", posture)
	}
	if fp, _ := posture["webhook_pqc_fingerprint"].(string); !strings.HasPrefix(fp, "PQC-SHA256:") {
		t.Fatalf("expected webhook PQC fingerprint, got %q", fp)
	}

	// 1b. Native TLS mode (TLSEnabled=true) advertises X25519MLKEM768 only when negotiated.
	tlsSrv, _ := setupTestServerWithOptions(t, api.ServerOptions{TLSEnabled: true})
	tlsReq := httptest.NewRequest(http.MethodGet, "/api/v1/security/pqc", nil)
	tlsReq.TLS = &tls.ConnectionState{CurveID: tls.X25519MLKEM768}
	tlsRec := httptest.NewRecorder()
	tlsSrv.ServeHTTP(tlsRec, tlsReq)
	if got := tlsRec.Header().Get("X-Orchard-PQC-KEM"); got != "X25519MLKEM768" {
		t.Fatalf("expected X-Orchard-PQC-KEM=X25519MLKEM768 when negotiated, got %q", got)
	}
	classicalReq := httptest.NewRequest(http.MethodGet, "/api/v1/security/pqc", nil)
	classicalReq.TLS = &tls.ConnectionState{CurveID: tls.X25519}
	classicalRec := httptest.NewRecorder()
	tlsSrv.ServeHTTP(classicalRec, classicalReq)
	if got := classicalRec.Header().Get("X-Orchard-PQC-KEM"); got != "" {
		t.Fatalf("expected empty X-Orchard-PQC-KEM for classical X25519 TLS, got %q", got)
	}
	var tlsPosture map[string]any
	if err := json.Unmarshal(tlsRec.Body.Bytes(), &tlsPosture); err != nil {
		t.Fatalf("decode tls posture: %v", err)
	}
	if tlsPosture["tls_termination"] != "orchard-native" || tlsPosture["tls_kem"] != "X25519MLKEM768" {
		t.Fatalf("unexpected native TLS posture payload: %+v", tlsPosture)
	}

	// 2. Register user & generate PQC key via 1-click endpoint.
	regBody := bytes.NewBufferString(`{"username":"pqcalice","email":"pqcalice@example.com"}`)
	regReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", regBody)
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated && regRec.Code != http.StatusOK {
		t.Fatalf("register user status=%d body=%s", regRec.Code, regRec.Body.String())
	}
	var regResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(regRec.Body.Bytes(), &regResp); err != nil || regResp.Token == "" {
		t.Fatalf("decode register token: err=%v body=%s", err, regRec.Body.String())
	}
	token := regResp.Token
	genBody := bytes.NewBufferString(`{"name":"laptop-mldsa65"}`)
	genReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/pqc-keys/generate", genBody)
	genReq.Header.Set("Authorization", "Bearer "+token)
	genReq.Header.Set("Content-Type", "application/json")
	genRec := httptest.NewRecorder()
	srv.ServeHTTP(genRec, genReq)
	if genRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for pqc keygen, got %d: %s", genRec.Code, genRec.Body.String())
	}
	var genResp struct {
		Fingerprint   string `json:"fingerprint"`
		PublicKey     string `json:"public_key"`
		PrivateKeyPEM string `json:"private_key_pem"`
	}
	if err := json.Unmarshal(genRec.Body.Bytes(), &genResp); err != nil {
		t.Fatalf("decode keygen resp: %v", err)
	}
	if !strings.HasPrefix(genResp.Fingerprint, "PQC-SHA256:") {
		t.Fatalf("expected PQC-SHA256 fingerprint, got %q", genResp.Fingerprint)
	}
	priv, err := pqc.ParsePrivateKeyPEM([]byte(genResp.PrivateKeyPEM))
	if err != nil {
		t.Fatalf("ParsePrivateKeyPEM: %v", err)
	}
	if priv.Public().Fingerprint() != genResp.Fingerprint {
		t.Fatalf("returned PEM fingerprint mismatch")
	}

	// 3. Uploading an externally generated Graft PQC key via /api/v1/user/ssh-keys also works.
	_, extPub, err := pqc.GenerateHybridKeypair()
	if err != nil {
		t.Fatal(err)
	}
	uploadPayload, _ := json.Marshal(map[string]string{
		"name":       "cli-pqc-key",
		"public_key": string(extPub.MarshalAuthorized()),
	})
	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/ssh-keys", bytes.NewReader(uploadPayload))
	upReq.Header.Set("Authorization", "Bearer "+token)
	upReq.Header.Set("Content-Type", "application/json")
	upRec := httptest.NewRecorder()
	srv.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 uploading PQC key via /ssh-keys, got %d: %s", upRec.Code, upRec.Body.String())
	}
}

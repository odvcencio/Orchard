package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/api"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestReleaseAssetsLifecycle(t *testing.T) {
	server, db := setupTestServerWithOptions(t, api.ServerOptions{
		ReleaseAllowed: []string{"alice"},
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	token := registerAndGetToken(t, ts.URL, "alice")
	createRepo(t, ts.URL, token, "repo", false)
	seedReleaseTestTags(t, db, "alice", "repo")

	firstAsset := uploadReleaseTestAsset(t, ts.URL, token, "alice", "repo", "v1.0.0", "orchard-linux-amd64.tar.gz", []byte("release-binary"))
	secondAsset := uploadReleaseTestAsset(t, ts.URL, token, "alice", "repo", "v0.1.0", "checksums.txt", []byte("sha256:1234"))

	authList := getReleaseList(t, withBearerToken(http.MethodGet, ts.URL+"/api/v1/repos/alice/repo/releases", token, nil))
	if !authList.Enabled {
		t.Fatal("expected releases to be enabled for allowlisted owner")
	}
	if !authList.CanManageAssets {
		t.Fatal("expected authenticated owner to manage release assets")
	}
	if len(authList.Releases) != 2 {
		t.Fatalf("expected 2 releases, got %d", len(authList.Releases))
	}

	releasesByName := make(map[string]service.Release, len(authList.Releases))
	for _, release := range authList.Releases {
		releasesByName[release.Name] = release
	}

	annotated := releasesByName["v1.0.0"]
	if annotated.Message != "Release v1.0.0" {
		t.Fatalf("annotated release message = %q, want %q", annotated.Message, "Release v1.0.0")
	}
	if len(annotated.Assets) != 1 || annotated.Assets[0].ID != firstAsset.ID {
		t.Fatalf("annotated release assets = %+v, want asset id %d", annotated.Assets, firstAsset.ID)
	}

	lightweight := releasesByName["v0.1.0"]
	if lightweight.Message != "" {
		t.Fatalf("lightweight release message = %q, want empty", lightweight.Message)
	}
	if len(lightweight.Assets) != 1 || lightweight.Assets[0].ID != secondAsset.ID {
		t.Fatalf("lightweight release assets = %+v, want asset id %d", lightweight.Assets, secondAsset.ID)
	}

	anonList := getReleaseList(t, mustNewRequest(http.MethodGet, ts.URL+"/api/v1/repos/alice/repo/releases", nil))
	if !anonList.Enabled {
		t.Fatal("expected anonymous release list to expose enabled state")
	}
	if anonList.CanManageAssets {
		t.Fatal("expected anonymous release list to deny asset management")
	}

	resp, err := http.Get(fmt.Sprintf("%s/api/v1/repos/alice/repo/release-assets/%d", ts.URL, firstAsset.ID))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download release asset: expected 200, got %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "release-binary" {
		t.Fatalf("downloaded release asset = %q, want %q", string(body), "release-binary")
	}

	deleteReq := withBearerToken(
		http.MethodDelete,
		fmt.Sprintf("%s/api/v1/repos/alice/repo/release-assets/%d", ts.URL, firstAsset.ID),
		token,
		nil,
	)
	deleteResp, err := http.DefaultClient.Do(deleteReq)
	if err != nil {
		t.Fatal(err)
	}
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete release asset: expected 204, got %d", deleteResp.StatusCode)
	}
	deleteResp.Body.Close()

	resp, err = http.Get(fmt.Sprintf("%s/api/v1/repos/alice/repo/release-assets/%d", ts.URL, firstAsset.ID))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted release asset should 404, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	afterDelete := getReleaseList(t, withBearerToken(http.MethodGet, ts.URL+"/api/v1/repos/alice/repo/releases", token, nil))
	annotated = service.Release{}
	for _, release := range afterDelete.Releases {
		if release.Name == "v1.0.0" {
			annotated = release
			break
		}
	}
	if len(annotated.Assets) != 0 {
		t.Fatalf("expected annotated release assets to be empty after delete, got %+v", annotated.Assets)
	}
}

func TestUploadReleaseAssetRejectsMissingTag(t *testing.T) {
	server, _ := setupTestServerWithOptions(t, api.ServerOptions{
		ReleaseAllowed: []string{"alice"},
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	token := registerAndGetToken(t, ts.URL, "alice")
	createRepo(t, ts.URL, token, "repo", false)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "orchard-linux-amd64.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("release-binary")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := withBearerToken(
		http.MethodPost,
		ts.URL+"/api/v1/repos/alice/repo/release-assets?tag="+url.QueryEscape("missing"),
		token,
		&body,
	)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("upload missing release tag: expected 404, got %d", resp.StatusCode)
	}
}

func TestReleaseAssetsDisabledForNonAllowlistedRepo(t *testing.T) {
	server, db := setupTestServerWithOptions(t, api.ServerOptions{
		ReleaseAllowed: []string{"alice"},
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	aliceToken := registerAndGetToken(t, ts.URL, "alice")
	createRepo(t, ts.URL, aliceToken, "allowed", false)
	seedReleaseTestTags(t, db, "alice", "allowed")
	uploadReleaseTestAsset(t, ts.URL, aliceToken, "alice", "allowed", "v1.0.0", "orchard-linux-amd64.tar.gz", []byte("release-binary"))

	bobToken := registerAndGetToken(t, ts.URL, "bob")
	createRepo(t, ts.URL, bobToken, "blocked", false)
	seedReleaseTestTags(t, db, "bob", "blocked")

	blockedList := getReleaseList(t, withBearerToken(http.MethodGet, ts.URL+"/api/v1/repos/bob/blocked/releases", bobToken, nil))
	if blockedList.Enabled {
		t.Fatal("expected releases to be disabled for non-allowlisted owner")
	}
	if blockedList.CanManageAssets {
		t.Fatal("expected release asset management to be disabled for non-allowlisted owner")
	}
	if len(blockedList.Releases) != 0 {
		t.Fatalf("expected no releases for non-allowlisted owner, got %d", len(blockedList.Releases))
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "orchard-linux-amd64.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("release-binary")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	uploadReq := withBearerToken(
		http.MethodPost,
		ts.URL+"/api/v1/repos/bob/blocked/release-assets?tag="+url.QueryEscape("v1.0.0"),
		bobToken,
		&body,
	)
	uploadReq.Header.Set("Content-Type", writer.FormDataContentType())
	uploadResp, err := http.DefaultClient.Do(uploadReq)
	if err != nil {
		t.Fatal(err)
	}
	if uploadResp.StatusCode != http.StatusNotFound {
		t.Fatalf("upload release asset for blocked repo: expected 404, got %d", uploadResp.StatusCode)
	}
	uploadResp.Body.Close()

	allowedList := getReleaseList(t, mustNewRequest(http.MethodGet, ts.URL+"/api/v1/repos/alice/allowed/releases", nil))
	if !allowedList.Enabled {
		t.Fatal("expected releases to remain enabled for allowlisted owner")
	}
	if len(allowedList.Releases) != 1 {
		t.Fatalf("expected allowlisted repo releases to remain visible, got %d", len(allowedList.Releases))
	}
}

func seedReleaseTestTags(t *testing.T, db database.DB, owner, repo string) {
	t.Helper()

	repoModel, err := db.GetRepository(context.Background(), owner, repo)
	if err != nil {
		t.Fatal(err)
	}
	store, err := gotstore.Open(repoModel.StoragePath)
	if err != nil {
		t.Fatal(err)
	}

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "README.md", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice <alice@example.com>",
		Timestamp: 1_700_000_000,
		Message:   "initial release commit",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("tags/v0.1.0", commitHash); err != nil {
		t.Fatal(err)
	}

	tagData := []byte("object " + string(commitHash) + "\n" +
		"type commit\n" +
		"tag v1.0.0\n" +
		"tagger Bob <bob@example.com> 1700001000 +0000\n" +
		"\n" +
		"Release v1.0.0\n")
	tagObjHash, err := store.Objects.WriteTag(&object.TagObj{
		TargetHash: commitHash,
		Data:       tagData,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("tags/v1.0.0", tagObjHash); err != nil {
		t.Fatal(err)
	}
}

func uploadReleaseTestAsset(
	t *testing.T,
	baseURL string,
	token string,
	owner string,
	repo string,
	tag string,
	filename string,
	contents []byte,
) *models.ReleaseAsset {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := withBearerToken(
		http.MethodPost,
		fmt.Sprintf("%s/api/v1/repos/%s/%s/release-assets?tag=%s", baseURL, owner, repo, url.QueryEscape(tag)),
		token,
		&body,
	)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload release asset: expected 201, got %d (%s)", resp.StatusCode, string(bodyBytes))
	}

	var asset models.ReleaseAsset
	if err := json.NewDecoder(resp.Body).Decode(&asset); err != nil {
		t.Fatal(err)
	}
	return &asset
}

func getReleaseList(t *testing.T, req *http.Request) struct {
	Releases        []service.Release `json:"releases"`
	Enabled         bool              `json:"enabled"`
	CanManageAssets bool              `json:"can_manage_assets"`
} {
	t.Helper()

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("list releases: expected 200, got %d (%s)", resp.StatusCode, string(body))
	}

	var payload struct {
		Releases        []service.Release `json:"releases"`
		Enabled         bool              `json:"enabled"`
		CanManageAssets bool              `json:"can_manage_assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func withBearerToken(method, urlString, token string, body io.Reader) *http.Request {
	req := mustNewRequest(method, urlString, body)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func mustNewRequest(method, urlString string, body io.Reader) *http.Request {
	req, err := http.NewRequest(method, urlString, body)
	if err != nil {
		panic(err)
	}
	return req
}

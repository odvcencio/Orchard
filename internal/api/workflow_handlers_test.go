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
	"strings"
	"testing"

	"github.com/odvcencio/orchard/internal/models"
)

func TestWorkflowEndpointsAndHistorySync(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	token := registerAndGetToken(t, ts.URL, "alice")
	createRepo(t, ts.URL, token, "repo", false)

	createReqBody := `{"name":"Build","slug":"build","description":"build and test","allow_manual_dispatch":true,"enabled":true,"default_ref":"main"}`
	createResp := authJSONRequest(t, http.MethodPost, ts.URL+"/api/v1/repos/alice/repo/actions/workflows", token, createReqBody)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create workflow: expected 201, got %d (%s)", createResp.StatusCode, readResponseBody(t, createResp))
	}
	var created models.RepoWorkflow
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createResp.Body.Close()
	if created.ID == 0 || created.Slug != "build" {
		t.Fatalf("unexpected workflow payload: %+v", created)
	}

	listResp := authJSONRequest(t, http.MethodGet, ts.URL+"/api/v1/repos/alice/repo/actions/workflows", token, "")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("list workflows: expected 200, got %d (%s)", listResp.StatusCode, readResponseBody(t, listResp))
	}
	var workflows []models.RepoWorkflow
	if err := json.NewDecoder(listResp.Body).Decode(&workflows); err != nil {
		t.Fatal(err)
	}
	listResp.Body.Close()
	if len(workflows) != 1 || workflows[0].ID != created.ID {
		t.Fatalf("unexpected workflow list: %+v", workflows)
	}

	dispatchBody := `{"ref":"feature"}`
	dispatchResp := authJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/workflows/%d/dispatch", ts.URL, created.ID),
		token,
		dispatchBody,
	)
	if dispatchResp.StatusCode != http.StatusCreated {
		t.Fatalf("dispatch workflow: expected 201, got %d (%s)", dispatchResp.StatusCode, readResponseBody(t, dispatchResp))
	}
	var dispatched models.WorkflowRun
	if err := json.NewDecoder(dispatchResp.Body).Decode(&dispatched); err != nil {
		t.Fatal(err)
	}
	dispatchResp.Body.Close()
	if dispatched.Trigger != "workflow_dispatch" || dispatched.Ref != "feature" {
		t.Fatalf("unexpected dispatched run: %+v", dispatched)
	}

	rerunResp := authJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d/rerun", ts.URL, dispatched.ID),
		token,
		"",
	)
	if rerunResp.StatusCode != http.StatusCreated {
		t.Fatalf("rerun workflow: expected 201, got %d (%s)", rerunResp.StatusCode, readResponseBody(t, rerunResp))
	}
	var rerun models.WorkflowRun
	if err := json.NewDecoder(rerunResp.Body).Decode(&rerun); err != nil {
		t.Fatal(err)
	}
	rerunResp.Body.Close()
	if rerun.Attempt != dispatched.Attempt+1 || rerun.RunNumber != dispatched.RunNumber {
		t.Fatalf("unexpected rerun payload: %+v", rerun)
	}

	prNumber := createPRNumber(t, ts.URL, token, "alice", "repo", "feature", "main")
	checkReq, _ := http.NewRequest(http.MethodPost,
		fmt.Sprintf("%s/api/v1/repos/alice/repo/pulls/%d/checks", ts.URL, prNumber),
		bytes.NewBufferString(`{"name":"ci/build","status":"completed","conclusion":"success","details_url":"https://example.test/checks/1","head_commit":"abc123"}`),
	)
	checkReq.Header.Set("Authorization", "Bearer "+token)
	checkReq.Header.Set("Content-Type", "application/json")
	checkResp, err := http.DefaultClient.Do(checkReq)
	if err != nil {
		t.Fatal(err)
	}
	if checkResp.StatusCode != http.StatusOK {
		t.Fatalf("upsert check run: expected 200, got %d (%s)", checkResp.StatusCode, readResponseBody(t, checkResp))
	}
	checkResp.Body.Close()

	runsResp := authJSONRequest(t, http.MethodGet, ts.URL+"/api/v1/repos/alice/repo/actions/runs", token, "")
	if runsResp.StatusCode != http.StatusOK {
		t.Fatalf("list workflow runs: expected 200, got %d (%s)", runsResp.StatusCode, readResponseBody(t, runsResp))
	}
	var runs []models.WorkflowRun
	if err := json.NewDecoder(runsResp.Body).Decode(&runs); err != nil {
		t.Fatal(err)
	}
	runsResp.Body.Close()
	if len(runs) != 3 {
		t.Fatalf("expected 3 workflow runs, got %d (%+v)", len(runs), runs)
	}

	var foundCheckRun bool
	for _, run := range runs {
		if run.Trigger == "check_run" && strings.TrimSpace(run.WorkflowName) == "ci/build" {
			foundCheckRun = true
			break
		}
	}
	if !foundCheckRun {
		t.Fatalf("expected synced check run in workflow history, got %+v", runs)
	}

	repo, err := db.GetRepository(context.Background(), "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}
	storedRuns, err := db.ListWorkflowRunsPage(context.Background(), repo.ID, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(storedRuns) == 0 {
		t.Fatal("expected workflow runs to persist in the database")
	}
}

func TestWorkflowRunDetailLogsAndArtifacts(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	token := registerAndGetToken(t, ts.URL, "alice")
	createRepo(t, ts.URL, token, "repo", false)

	createResp := authJSONRequest(t, http.MethodPost, ts.URL+"/api/v1/repos/alice/repo/actions/workflows", token, `{"name":"Build","slug":"build","allow_manual_dispatch":true,"enabled":true,"default_ref":"main"}`)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create workflow: expected 201, got %d (%s)", createResp.StatusCode, readResponseBody(t, createResp))
	}
	var created models.RepoWorkflow
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createResp.Body.Close()

	dispatchResp := authJSONRequest(t, http.MethodPost, fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/workflows/%d/dispatch", ts.URL, created.ID), token, `{"ref":"main"}`)
	if dispatchResp.StatusCode != http.StatusCreated {
		t.Fatalf("dispatch workflow: expected 201, got %d (%s)", dispatchResp.StatusCode, readResponseBody(t, dispatchResp))
	}
	var run models.WorkflowRun
	if err := json.NewDecoder(dispatchResp.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	dispatchResp.Body.Close()

	createTokenReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/repos/alice/repo/runners/tokens", bytes.NewBufferString(`{"name":"workflow-runner","expires_in_hours":24}`))
	createTokenReq.Header.Set("Authorization", "Bearer "+token)
	createTokenReq.Header.Set("Content-Type", "application/json")
	createTokenResp, err := http.DefaultClient.Do(createTokenReq)
	if err != nil {
		t.Fatal(err)
	}
	defer createTokenResp.Body.Close()
	if createTokenResp.StatusCode != http.StatusCreated {
		t.Fatalf("create runner token: expected 201, got %d (%s)", createTokenResp.StatusCode, readResponseBody(t, createTokenResp))
	}
	var tokenPayload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(createTokenResp.Body).Decode(&tokenPayload); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(tokenPayload.Token) == "" {
		t.Fatal("runner token response missing token")
	}

	logReq, _ := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d/log", ts.URL, run.ID), bytes.NewBufferString("runner log contents"))
	logReq.Header.Set("Authorization", "Runner "+tokenPayload.Token)
	logReq.Header.Set("Content-Type", "text/plain")
	logResp, err := http.DefaultClient.Do(logReq)
	if err != nil {
		t.Fatal(err)
	}
	if logResp.StatusCode != http.StatusNoContent {
		t.Fatalf("update workflow log: expected 204, got %d (%s)", logResp.StatusCode, readResponseBody(t, logResp))
	}
	logResp.Body.Close()

	var uploadBody bytes.Buffer
	writer := multipart.NewWriter(&uploadBody)
	part, err := writer.CreateFormFile("file", "workflow-artifact.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("artifact payload")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	uploadReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d/artifacts", ts.URL, run.ID), &uploadBody)
	uploadReq.Header.Set("Authorization", "Runner "+tokenPayload.Token)
	uploadReq.Header.Set("Content-Type", writer.FormDataContentType())
	uploadResp, err := http.DefaultClient.Do(uploadReq)
	if err != nil {
		t.Fatal(err)
	}
	if uploadResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload workflow artifact: expected 201, got %d (%s)", uploadResp.StatusCode, readResponseBody(t, uploadResp))
	}
	var artifact models.WorkflowRunArtifact
	if err := json.NewDecoder(uploadResp.Body).Decode(&artifact); err != nil {
		t.Fatal(err)
	}
	uploadResp.Body.Close()
	if artifact.ID == 0 || artifact.RunID != run.ID || artifact.Name != "workflow-artifact.txt" {
		t.Fatalf("unexpected artifact payload: %+v", artifact)
	}

	detailResp := authJSONRequest(t, http.MethodGet, fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d", ts.URL, run.ID), token, "")
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("get workflow run detail: expected 200, got %d (%s)", detailResp.StatusCode, readResponseBody(t, detailResp))
	}
	var detail models.WorkflowRunDetail
	if err := json.NewDecoder(detailResp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	detailResp.Body.Close()
	if detail.LogText != "runner log contents" {
		t.Fatalf("unexpected log text: %q", detail.LogText)
	}
	if len(detail.Artifacts) != 1 || detail.Artifacts[0].ID != artifact.ID {
		t.Fatalf("unexpected artifacts: %+v", detail.Artifacts)
	}

	rawLogResp, err := http.Get(fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d/log", ts.URL, run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if rawLogResp.StatusCode != http.StatusOK {
		t.Fatalf("get workflow log: expected 200, got %d", rawLogResp.StatusCode)
	}
	rawLog, err := io.ReadAll(rawLogResp.Body)
	rawLogResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(rawLog) != "runner log contents" {
		t.Fatalf("unexpected raw log: %q", string(rawLog))
	}

	artifactResp, err := http.Get(fmt.Sprintf("%s/api/v1/repos/alice/repo/actions/runs/%d/artifacts/%d", ts.URL, run.ID, artifact.ID))
	if err != nil {
		t.Fatal(err)
	}
	if artifactResp.StatusCode != http.StatusOK {
		t.Fatalf("download workflow artifact: expected 200, got %d", artifactResp.StatusCode)
	}
	downloadedArtifact, err := io.ReadAll(artifactResp.Body)
	artifactResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(downloadedArtifact) != "artifact payload" {
		t.Fatalf("unexpected artifact download: %q", string(downloadedArtifact))
	}
}

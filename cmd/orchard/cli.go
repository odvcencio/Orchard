package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/odvcencio/orchard/internal/mcp"
)

// ── HTTP client (reuses MCP auth resolution) ─────────────

type cliClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

func newCLIClient() (*cliClient, error) {
	mcpClient, err := mcp.NewClient()
	if err != nil {
		return nil, err
	}
	return &cliClient{
		baseURL:    mcpClient.BaseURL(),
		token:      mcpClient.Token(),
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func (c *cliClient) get(ctx context.Context, path string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

func (c *cliClient) post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *cliClient) del(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	_, err = c.do(req)
	return err
}

func (c *cliClient) do(req *http.Request) (json.RawMessage, error) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode == http.StatusNoContent {
		return json.RawMessage(`{"ok":true}`), nil
	}
	if resp.StatusCode >= 400 {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("%s", errResp.Error)
		}
		return nil, fmt.Errorf("%s: %s", resp.Status, string(body))
	}
	return json.RawMessage(body), nil
}

// ── Command: whoami ──────────────────────────────────────

func cmdWhoami(_ []string) {
	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	data, err := client.get(context.Background(), "/api/v1/user")
	if err != nil {
		fatal(err)
	}
	var user struct {
		ID       int    `json:"id"`
		Username string `json:"username"`
		Email    string `json:"email"`
		IsAdmin  bool   `json:"is_admin"`
	}
	if err := json.Unmarshal(data, &user); err != nil {
		fatal(err)
	}
	fmt.Printf("Logged in as %s (%s)\n", user.Username, user.Email)
	if user.IsAdmin {
		fmt.Println("Role: admin")
	}
	fmt.Printf("Server: %s\n", client.baseURL)
}

// ── Command: repos ───────────────────────────────────────

func cmdRepos(args []string) {
	fs := flag.NewFlagSet("repos", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard repos\n\nList your repositories.\n")
	}
	fs.Parse(args)

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	data, err := client.get(context.Background(), "/api/v1/user/repos")
	if err != nil {
		fatal(err)
	}
	var repos []struct {
		OwnerName   string `json:"owner_name"`
		Name        string `json:"name"`
		Description string `json:"description"`
		IsPrivate   bool   `json:"is_private"`
	}
	if err := json.Unmarshal(data, &repos); err != nil {
		fatal(err)
	}
	if len(repos) == 0 {
		fmt.Println("No repositories found.")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REPO\tVISIBILITY\tDESCRIPTION")
	for _, r := range repos {
		vis := "public"
		if r.IsPrivate {
			vis = "private"
		}
		desc := r.Description
		if len(desc) > 60 {
			desc = desc[:57] + "..."
		}
		fmt.Fprintf(w, "%s/%s\t%s\t%s\n", r.OwnerName, r.Name, vis, desc)
	}
	w.Flush()
}

// ── Command: repo ────────────────────────────────────────

func cmdRepo(args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: orchard repo <subcommand>\n\nSubcommands:\n  create   Create a new repository\n")
		os.Exit(1)
	}
	switch args[0] {
	case "create":
		cmdRepoCreate(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown repo subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func cmdRepoCreate(args []string) {
	// Reorder args so flags come before the positional name argument,
	// since Go's flag package stops parsing at the first non-flag arg.
	var flags, positional []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else {
			positional = append(positional, a)
		}
	}
	reordered := append(flags, positional...)

	fs := flag.NewFlagSet("repo create", flag.ExitOnError)
	desc := fs.String("desc", "", "Repository description")
	private := fs.Bool("private", false, "Create a private repository")
	readme := fs.Bool("readme", false, "Initialize with a README")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard repo create <name> [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(reordered)

	if fs.NArg() < 1 {
		fs.Usage()
		os.Exit(1)
	}
	name := fs.Arg(0)

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	body := map[string]any{
		"name":        name,
		"description": *desc,
		"private":     *private,
		"init_readme": *readme,
	}
	data, err := client.post(context.Background(), "/api/v1/repos", body)
	if err != nil {
		fatal(err)
	}
	var repo struct {
		OwnerName string `json:"owner_name"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(data, &repo); err != nil {
		fatal(err)
	}
	fmt.Printf("Created repository %s/%s\n", repo.OwnerName, repo.Name)
}

// ── Command: prs ─────────────────────────────────────────

func cmdPRs(args []string) {
	fs := flag.NewFlagSet("prs", flag.ExitOnError)
	state := fs.String("state", "open", "Filter by state (open, closed, merged)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard prs <owner/repo> [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if fs.NArg() < 1 {
		fs.Usage()
		os.Exit(1)
	}
	owner, repo, err := splitOwnerRepo(fs.Arg(0))
	if err != nil {
		fatal(err)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	path := fmt.Sprintf("/api/v1/repos/%s/%s/pulls?state=%s", owner, repo, *state)
	data, err := client.get(context.Background(), path)
	if err != nil {
		fatal(err)
	}
	var prs []struct {
		Number       int    `json:"number"`
		Title        string `json:"title"`
		State        string `json:"state"`
		IsDraft      bool   `json:"is_draft"`
		AuthorName   string `json:"author_name"`
		SourceBranch string `json:"source_branch"`
	}
	if err := json.Unmarshal(data, &prs); err != nil {
		fatal(err)
	}
	if len(prs) == 0 {
		fmt.Printf("No %s pull requests.\n", *state)
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "#\tTITLE\tBRANCH\tAUTHOR\tSTATE")
	for _, pr := range prs {
		title := pr.Title
		if len(title) > 50 {
			title = title[:47] + "..."
		}
		stateLabel := pr.State
		if pr.IsDraft && pr.State == "open" {
			stateLabel = "draft"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", pr.Number, title, pr.SourceBranch, pr.AuthorName, stateLabel)
	}
	w.Flush()
}

// ── Command: pr ──────────────────────────────────────────

func cmdPR(args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: orchard pr <subcommand>\n\nSubcommands:\n  create   Create a pull request\n  merge    Merge a pull request\n  view     View pull request details\n")
		os.Exit(1)
	}
	switch args[0] {
	case "create":
		cmdPRCreate(args[1:])
	case "merge":
		cmdPRMerge(args[1:])
	case "view":
		cmdPRView(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown pr subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func cmdPRCreate(args []string) {
	fs := flag.NewFlagSet("pr create", flag.ExitOnError)
	title := fs.String("title", "", "Pull request title (required)")
	body := fs.String("body", "", "Pull request description")
	source := fs.String("source", "", "Source branch (required)")
	target := fs.String("target", "", "Target branch (default: repo default)")
	draft := fs.Bool("draft", false, "Create as a draft pull request")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard pr create <owner/repo> [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if fs.NArg() < 1 || *title == "" || *source == "" {
		fs.Usage()
		os.Exit(1)
	}
	owner, repo, err := splitOwnerRepo(fs.Arg(0))
	if err != nil {
		fatal(err)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	reqBody := map[string]any{
		"title":         *title,
		"body":          *body,
		"source_branch": *source,
		"draft":         *draft,
	}
	if *target != "" {
		reqBody["target_branch"] = *target
	}
	data, err := client.post(context.Background(), fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner, repo), reqBody)
	if err != nil {
		fatal(err)
	}
	var pr struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(data, &pr); err != nil {
		fatal(err)
	}
	if *draft {
		fmt.Printf("Created draft pull request #%d: %s\n", pr.Number, pr.Title)
		return
	}
	fmt.Printf("Created pull request #%d: %s\n", pr.Number, pr.Title)
}

func cmdPRMerge(args []string) {
	fs := flag.NewFlagSet("pr merge", flag.ExitOnError)
	number := fs.Int("number", 0, "Pull request number (required)")
	method := fs.String("method", "structural", "Merge method: structural or squash")
	deleteSourceBranch := fs.Bool("delete-source-branch", true, "Delete the source branch after merge")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard pr merge <owner/repo> -number <n>\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if fs.NArg() < 1 || *number <= 0 {
		fs.Usage()
		os.Exit(1)
	}
	owner, repo, err := splitOwnerRepo(fs.Arg(0))
	if err != nil {
		fatal(err)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	deleteSourceBranchSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "delete-source-branch" {
			deleteSourceBranchSet = true
		}
	})
	payload := map[string]any{
		"merge_method": *method,
	}
	if deleteSourceBranchSet {
		payload["delete_source_branch"] = *deleteSourceBranch
	}
	respData, err := client.post(context.Background(), fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner, repo, *number), payload)
	if err != nil {
		fatal(err)
	}
	var resp struct {
		MergeMethod         string `json:"merge_method"`
		SourceBranchDeleted bool   `json:"source_branch_deleted"`
	}
	if err := json.Unmarshal(respData, &resp); err != nil {
		fatal(err)
	}
	fmt.Printf("Merged pull request #%d using %s", *number, resp.MergeMethod)
	if resp.SourceBranchDeleted {
		fmt.Print(" and deleted the source branch")
	}
	fmt.Println()
}

func cmdPRView(args []string) {
	fs := flag.NewFlagSet("pr view", flag.ExitOnError)
	number := fs.Int("number", 0, "Pull request number (required)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard pr view <owner/repo> -number <n>\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if fs.NArg() < 1 || *number <= 0 {
		fs.Usage()
		os.Exit(1)
	}
	owner, repo, err := splitOwnerRepo(fs.Arg(0))
	if err != nil {
		fatal(err)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	data, err := client.get(context.Background(), fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner, repo, *number))
	if err != nil {
		fatal(err)
	}
	var pr struct {
		Number       int    `json:"number"`
		Title        string `json:"title"`
		Body         string `json:"body"`
		State        string `json:"state"`
		IsDraft      bool   `json:"is_draft"`
		AuthorName   string `json:"author_name"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		CreatedAt    string `json:"created_at"`
	}
	if err := json.Unmarshal(data, &pr); err != nil {
		fatal(err)
	}
	fmt.Printf("#%d %s\n", pr.Number, pr.Title)
	stateLabel := pr.State
	if pr.IsDraft && pr.State == "open" {
		stateLabel = "draft"
	}
	fmt.Printf("State:  %s\n", stateLabel)
	fmt.Printf("Author: %s\n", pr.AuthorName)
	fmt.Printf("Branch: %s -> %s\n", pr.SourceBranch, pr.TargetBranch)
	fmt.Printf("Created: %s\n", pr.CreatedAt)
	if pr.Body != "" {
		fmt.Printf("\n%s\n", pr.Body)
	}
}

// ── Command: issues ──────────────────────────────────────

func cmdIssues(args []string) {
	fs := flag.NewFlagSet("issues", flag.ExitOnError)
	state := fs.String("state", "open", "Filter by state (open, closed)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard issues <owner/repo> [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if fs.NArg() < 1 {
		fs.Usage()
		os.Exit(1)
	}
	owner, repo, err := splitOwnerRepo(fs.Arg(0))
	if err != nil {
		fatal(err)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	data, err := client.get(context.Background(), fmt.Sprintf("/api/v1/repos/%s/%s/issues?state=%s", owner, repo, *state))
	if err != nil {
		fatal(err)
	}
	var issues []struct {
		Number     int    `json:"number"`
		Title      string `json:"title"`
		State      string `json:"state"`
		AuthorName string `json:"author_name"`
	}
	if err := json.Unmarshal(data, &issues); err != nil {
		fatal(err)
	}
	if len(issues) == 0 {
		fmt.Printf("No %s issues.\n", *state)
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "#\tTITLE\tAUTHOR\tSTATE")
	for _, iss := range issues {
		title := iss.Title
		if len(title) > 60 {
			title = title[:57] + "..."
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", iss.Number, title, iss.AuthorName, iss.State)
	}
	w.Flush()
}

// ── Command: token ───────────────────────────────────────

func cmdToken(args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: orchard token <subcommand>\n\nSubcommands:\n  create   Create an agent token\n  list     List agent tokens\n  revoke   Revoke an agent token\n")
		os.Exit(1)
	}
	switch args[0] {
	case "create":
		cmdTokenCreate(args[1:])
	case "list":
		cmdTokenList(args[1:])
	case "revoke":
		cmdTokenRevoke(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown token subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func cmdTokenCreate(args []string) {
	fs := flag.NewFlagSet("token create", flag.ExitOnError)
	name := fs.String("name", "", "Token name (required)")
	agentType := fs.String("agent", "custom", "Agent type (claude, codex, cursor, custom)")
	scopes := fs.String("scopes", "*", "Token scopes (*, read, write)")
	expiresIn := fs.Int("expires", 0, "Expiration in hours (0 = no expiry)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard token create [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if *name == "" {
		fs.Usage()
		os.Exit(1)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	body := map[string]any{
		"name":       *name,
		"agent_type": *agentType,
		"scopes":     *scopes,
	}
	if *expiresIn > 0 {
		body["expires_in_hours"] = *expiresIn
	}
	data, err := client.post(context.Background(), "/api/v1/user/agent-tokens", body)
	if err != nil {
		fatal(err)
	}
	var resp struct {
		Token string `json:"token"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		fatal(err)
	}
	fmt.Printf("Created agent token: %s\n", resp.Name)
	fmt.Printf("\n  %s\n\n", resp.Token)
	fmt.Println("Save this token now -- it won't be shown again.")
}

func cmdTokenList(args []string) {
	fs := flag.NewFlagSet("token list", flag.ExitOnError)
	fs.Parse(args)

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	data, err := client.get(context.Background(), "/api/v1/user/agent-tokens")
	if err != nil {
		fatal(err)
	}
	var tokens []struct {
		ID          int     `json:"id"`
		Name        string  `json:"name"`
		TokenPrefix string  `json:"token_prefix"`
		AgentType   string  `json:"agent_type"`
		Scopes      string  `json:"scopes"`
		LastUsedAt  *string `json:"last_used_at"`
		RevokedAt   *string `json:"revoked_at"`
	}
	if err := json.Unmarshal(data, &tokens); err != nil {
		fatal(err)
	}
	if len(tokens) == 0 {
		fmt.Println("No agent tokens.")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tPREFIX\tAGENT\tSCOPES\tSTATUS")
	for _, t := range tokens {
		status := "active"
		if t.RevokedAt != nil {
			status = "revoked"
		}
		fmt.Fprintf(w, "%d\t%s\t%s...\t%s\t%s\t%s\n", t.ID, t.Name, t.TokenPrefix, t.AgentType, t.Scopes, status)
	}
	w.Flush()
}

func cmdTokenRevoke(args []string) {
	fs := flag.NewFlagSet("token revoke", flag.ExitOnError)
	id := fs.Int("id", 0, "Token ID to revoke (required)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orchard token revoke -id <token-id>\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if *id <= 0 {
		fs.Usage()
		os.Exit(1)
	}

	client, err := newCLIClient()
	if err != nil {
		fatal(err)
	}
	if err := client.del(context.Background(), fmt.Sprintf("/api/v1/user/agent-tokens/%d", *id)); err != nil {
		fatal(err)
	}
	fmt.Printf("Revoked agent token %d\n", *id)
}

// ── Helpers ──────────────────────────────────────────────

func splitOwnerRepo(s string) (string, string, error) {
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("expected owner/repo format, got %q", s)
	}
	return parts[0], parts[1], nil
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "orchard: %v\n", err)
	os.Exit(1)
}

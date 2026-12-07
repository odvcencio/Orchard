package gosxui

import (
	"fmt"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func (u *UI) requireSignedInNode(ctx *server.Context, title string) (*models.User, gosx.Node, bool) {
	user := u.currentUser(ctx.Request)
	if user != nil {
		return user, gosx.Text(""), true
	}
	node := u.renderPage(ctx, pageOpts{Title: title}, gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
		gsxEmptyState("Sign in required", "Please sign in to access "+title+".", "Sign in", "/login"),
	))
	return nil, node, false
}

func (u *UI) pageDashboard(ctx *server.Context) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, "Dashboard")
	if !ok {
		return unauth
	}

	var repos []models.Repository
	if u.deps.DB != nil {
		if list, err := u.deps.DB.ListUserRepositories(ctx.Request.Context(), user.ID); err == nil {
			repos = list
		}
	}
	var notifs []models.Notification
	if u.deps.DB != nil {
		if list, err := u.deps.DB.ListNotificationsPage(ctx.Request.Context(), user.ID, false, 10, 0); err == nil {
			notifs = list
		}
	}

	var repoRows []gosx.Node
	for _, repo := range repos {
		owner := nonEmpty(repo.OwnerName, user.Username)
		vis := "Public"
		if repo.IsPrivate {
			vis = "Private"
		}
		repoRows = append(repoRows, gosx.El("tr",
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+owner+"/"+repo.Name), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(owner+"/"+repo.Name))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(vis))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(nonEmpty(repo.DefaultBranch, "main")))),
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+owner+"/"+repo.Name+"/agents"), gosx.Attr("class", "btn btn-ghost btn-sm")), gosx.Text("Agents"))),
		))
	}

	var notifItems []gosx.Node
	for _, n := range notifs {
		notifItems = append(notifItems, gosx.El("div", gosx.Attrs(gosx.Attr("style", "padding:0.65rem 0;border-bottom:1px solid var(--border);font-size:0.84rem")),
			gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-weight:600")), gosx.Text(n.Title)),
			gosx.El("div", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);font-size:0.78rem")), gosx.Text(relativeTime(n.CreatedAt))),
		))
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:1.5rem")),
			gosx.El("div",
				gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0")), gosx.Text("Welcome back, @"+user.Username)),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.3rem 0 0;color:var(--muted-fg)")), gosx.Text("Your repositories, pull requests, and recent activity.")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/new"), gosx.Attr("class", "btn btn-primary")), gosx.Text("+ New Repository")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/settings"), gosx.Attr("class", "btn")), gosx.Text("Settings & Quotas")),
			),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2"), gosx.Attr("style", "grid-template-columns:1.5fr 1fr")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Your Repositories (%d)", len(repos)))),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/new"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Create")),
				),
				func() gosx.Node {
					if len(repoRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")),
							gsxEmptyState("No repositories yet", "Create a repository to start pushing Graft or Git commits.", "Create Repository", "/new"),
						)
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
						gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Repository")), gosx.El("th", gosx.Text("Visibility")), gosx.El("th", gosx.Text("Default Branch")), gosx.El("th", gosx.Text("")))),
						gosx.El("tbody", gosx.Fragment(repoRows...)),
					)
				}(),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Notifications")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/notifications"), gosx.Attr("class", "btn btn-ghost btn-sm")), gosx.Text("View all")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")),
					func() gosx.Node {
						if len(notifItems) == 0 {
							return gosx.El("p", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);font-size:0.85rem;margin:0")), gosx.Text("All caught up — no unread notifications."))
						}
						return gosx.Fragment(notifItems...)
					}(),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Dashboard", User: user}, body)
}

func (u *UI) pageNewRepo(ctx *server.Context) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, "New Repository")
	if !ok {
		return unauth
	}
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "padding:1.75rem")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.35rem")), gosx.Text("Create a new repository")),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0 0 1.4rem;color:var(--muted-fg);font-size:0.88rem")), gosx.Text("Works with Graft, standard Git over HTTPS or SSH, custom repository languages, and MCP agents.")),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/repos"), gosx.Attr("data-redirect", "/dashboard")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Repository Name")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "my-structural-project"), gosx.Attr("class", "input"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Description")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "description"), gosx.Attr("placeholder", "Short summary of your repository"), gosx.Attr("class", "input"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "is_private:bool"))),
						gosx.Text("Private repository"),
					),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Create Repository")),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "New Repository", User: user}, body)
}

func (u *UI) pageNewOrg(ctx *server.Context) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, "New Organization")
	if !ok {
		return unauth
	}
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "padding:1.75rem")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.35rem")), gosx.Text("Create Organization")),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/orgs"), gosx.Attr("data-redirect", "/dashboard")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Organization Handle")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("class", "input"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Display Name")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "display_name"), gosx.Attr("class", "input"))),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Create Organization")),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "New Organization", User: user}, body)
}

func (u *UI) pageNotifications(ctx *server.Context) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, "Notifications")
	if !ok {
		return unauth
	}
	var notifs []models.Notification
	if u.deps.DB != nil {
		if list, err := u.deps.DB.ListNotificationsPage(ctx.Request.Context(), user.ID, false, 50, 0); err == nil {
			notifs = list
		}
	}
	var rows []gosx.Node
	for _, n := range notifs {
		badge := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Read"))
		if n.ReadAt == nil {
			badge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Unread"))
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Text(n.Title))),
			gosx.El("td", gosx.Text(n.Body)),
			gosx.El("td", badge),
			gosx.El("td", gosx.Text(relativeTime(n.CreatedAt))),
		))
	}
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:1.25rem")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0")), gosx.Text("Notifications")),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/notifications/read-all"), gosx.Attr("data-redirect", "reload")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Mark All Read")),
			),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			func() gosx.Node {
				if len(rows) == 0 {
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gsxEmptyState("Inbox zero", "You have no notifications right now.", "Back to Dashboard", "/dashboard"))
				}
				return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
					gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Title")), gosx.El("th", gosx.Text("Details")), gosx.El("th", gosx.Text("State")), gosx.El("th", gosx.Text("When")))),
					gosx.El("tbody", gosx.Fragment(rows...)),
				)
			}(),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Notifications", User: user}, body)
}

func (u *UI) pageSettings(ctx *server.Context) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, "Settings")
	if !ok {
		return unauth
	}
	var sshKeys []models.SSHKey
	var passkeys []models.WebAuthnCredential
	var agentTokens []models.AgentToken
	var oauthIdents []models.OAuthIdentity
	if u.deps.DB != nil {
		sshKeys, _ = u.deps.DB.ListSSHKeys(ctx.Request.Context(), user.ID)
		passkeys, _ = u.deps.DB.ListWebAuthnCredentials(ctx.Request.Context(), user.ID)
		agentTokens, _ = u.deps.DB.ListAgentTokens(ctx.Request.Context(), user.ID)
		oauthIdents, _ = u.deps.DB.ListOAuthIdentities(ctx.Request.Context(), user.ID)
	}
	caps := u.authCaps()
	linkedByProvider := make(map[string]models.OAuthIdentity, len(oauthIdents))
	for _, oi := range oauthIdents {
		linkedByProvider[oi.Provider] = oi
	}
	var sub UserSubscriptionSnapshot
	if u.deps.UserSubscription != nil {
		sub = u.deps.UserSubscription(ctx.Request.Context(), user.ID)
	} else {
		sub = UserSubscriptionSnapshot{Plan: "free", SemanticDailyLimit: 25, ContextDailyLimit: 15}
	}

	semPct := 0
	if sub.SemanticDailyLimit > 0 {
		semPct = min(100, (sub.SemanticUsedToday*100)/sub.SemanticDailyLimit)
	}
	ctxPct := 0
	if sub.ContextDailyLimit > 0 {
		ctxPct = min(100, (sub.ContextUsedToday*100)/sub.ContextDailyLimit)
	}

	pqcKeyCount := 0
	var keyRows []gosx.Node
	for _, k := range sshKeys {
		isPQC := strings.HasPrefix(k.Fingerprint, "PQC-SHA256:") || strings.Contains(k.KeyType, "mldsa")
		if isPQC {
			pqcKeyCount++
		}
		typeBadge := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(k.KeyType))
		if isPQC {
			typeBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text("PQC · ML-DSA-65"))
		}
		keyRows = append(keyRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Text(k.Name))),
			gosx.El("td", typeBadge),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.75rem")), gosx.Text(k.Fingerprint))),
			gosx.El("td", gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/user/ssh-keys/%d", k.ID))), gosx.Text("Remove"))),
		))
	}

	var passkeyRows []gosx.Node
	for _, pk := range passkeys {
		passkeyRows = append(passkeyRows, gosx.El("tr",
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem")), gosx.Text(shortHash(pk.CredentialID)))),
			gosx.El("td", gosx.Text(relativeTime(pk.CreatedAt))),
			gosx.El("td", gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/user/passkeys/%d", pk.ID))), gosx.Text("Delete"))),
		))
	}

	var tokenRows []gosx.Node
	for _, tok := range agentTokens {
		if tok.RevokedAt != nil {
			continue
		}
		tokenRows = append(tokenRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Text(tok.Name))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(tok.TokenPrefix+"..."))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(tok.Scopes))),
			gosx.El("td", gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/user/agent-tokens/%d", tok.ID))), gosx.Text("Revoke"))),
		))
	}

	webhookFP := ""
	if u.deps.PQCFingerprint != nil {
		webhookFP = u.deps.PQCFingerprint()
	}

	oauthLinked := strings.TrimSpace(ctx.Request.URL.Query().Get("oauth_linked"))
	oauthErr := strings.TrimSpace(ctx.Request.URL.Query().Get("oauth_error"))
	var oauthBanner gosx.Node
	if oauthLinked != "" {
		oauthBanner = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-success")), gosx.Text("Connected "+oauthLinked+" account."))
	} else if oauthErr != "" {
		oauthBanner = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-error")), gosx.Text(oauthErr))
	}

	var passkeyRequiredBanner gosx.Node
	if caps.RequirePasskeyEnrollment && len(passkeys) == 0 {
		passkeyRequiredBanner = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-warning row-between")),
			gosx.El("span", gosx.Text("This instance requires a Passkey to create repositories and perform sensitive actions. Enroll one below to unlock full access.")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-action", "register-passkey")), iconPasskey(), gosx.Text("Enroll Passkey Now")),
		)
	}

	var oauthRows []gosx.Node
	for _, p := range caps.OAuthProviders {
		if linked, ok := linkedByProvider[p.ID]; ok {
			handle := nonEmpty(linked.ProviderUsername, linked.Email)
			oauthRows = append(oauthRows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "padding:0.55rem 0;border-bottom:1px solid var(--border)")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					iconOAuthProvider(p.ID),
					gosx.El("strong", gosx.Text(p.Name)),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Connected")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem;color:var(--muted-fg)")), gosx.Text(handle)),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", "/api/v1/user/oauth/"+p.ID)), gosx.Text("Disconnect")),
			))
		} else {
			oauthRows = append(oauthRows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "padding:0.55rem 0;border-bottom:1px solid var(--border)")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					iconOAuthProvider(p.ID),
					gosx.El("strong", gosx.Text(p.Name)),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Not connected")),
				),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", p.AuthURL+"?mode=link&returnTo=/settings"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-gosx-no-nav", "true")), gosx.Text("Connect")),
			))
		}
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section stack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0")), gosx.Text("Account Settings & Security")),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text("Post-Quantum Verified")),
		),
		oauthBanner,
		passkeyRequiredBanner,

		// Post-Quantum Cryptography Security Center
		gosx.El("div", gosx.Attrs(gosx.Attr("id", "pqc"), gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Post-Quantum Cryptography (PQC) Identity")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text(fmt.Sprintf("%d ML-DSA-65 keys", pqcKeyCount))),
				),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.75rem;color:var(--muted-fg)")), gosx.Text("Instance Webhook PQC: "+shortHash(nonEmpty(webhookFP, "active")))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded stack")),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:0.86rem;color:var(--muted-fg)")),
					gosx.Text("Generate a NIST FIPS 204 Hybrid Ed25519 + ML-DSA-65 signing keypair in one click. Orchard registers the public key immediately and returns your private PEM once for ~/.graft/id_pqc."),
				),
				gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "pqc-keygen"), gosx.Attr("data-endpoint", "/api/v1/user/pqc-keys/generate")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("placeholder", user.Username+"-workstation-pqc"), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1;min-width:220px"))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Generate & Register PQC Key")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "pqc-keygen-output"))),
			),
		),

		gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
			// Plan & Metered Quotas (hosted mode only)
			func() gosx.Node {
				if !u.deps.HostedMode {
					return gosx.Text("")
				}
				return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:0.85rem")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("Plan & Daily Quotas")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(strings.ToUpper(nonEmpty(sub.Plan, "free")))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")),
						gosx.El("div",
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "font-size:0.84rem")),
								gosx.El("span", gosx.Text("Hybrid Semantic Searches Today")),
								gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(fmt.Sprintf("%d / %d", sub.SemanticUsedToday, sub.SemanticDailyLimit))),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "meter-bar")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "meter-fill"), gosx.Attr("style", fmt.Sprintf("width:%d%%", semPct))))),
						),
						gosx.El("div",
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "font-size:0.84rem")),
								gosx.El("span", gosx.Text("Context Packs Today")),
								gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(fmt.Sprintf("%d / %d", sub.ContextUsedToday, sub.ContextDailyLimit))),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "meter-bar")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "meter-fill"), gosx.Attr("style", fmt.Sprintf("width:%d%%", ctxPct))))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.5rem")),
							gosx.El("a", gosx.Attrs(gosx.Attr("href", "/pricing"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Compare Plans")),
						),
					),
				)
			}(),

			// Connected OAuth Accounts
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text(fmt.Sprintf("Connected OAuth Accounts (%d)", len(oauthIdents)))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("OAuth 2.0 / OIDC")),
				),
				func() gosx.Node {
					if len(oauthRows) == 0 {
						return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:0.84rem;color:var(--muted-fg)")), gosx.Text("No OAuth providers configured on this server yet. Configure GitHub, Google, GitLab, or OIDC credentials via environment variables to enable one-click sign-in and account linking."))
					}
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack"), gosx.Attr("style", "gap:0")), gosx.Fragment(oauthRows...))
				}(),
			),

			// Hardware Passkeys (WebAuthn)
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text(fmt.Sprintf("Passkeys / WebAuthn (%d)", len(passkeys)))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-action", "register-passkey")), gosx.Text("+ Enroll Passkey")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "passkey-status"), gosx.Attr("style", "display:none"))),
				func() gosx.Node {
					if len(passkeyRows) == 0 {
						return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:0.84rem;color:var(--muted-fg)")), gosx.Text("Enroll a hardware security key or platform biometric passkey for phishing-resistant login."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(passkeyRows...)))
				}(),
			),

			// Agent Tokens
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text(fmt.Sprintf("Agent / MCP Tokens (%d)", len(tokenRows)))),
				func() gosx.Node {
					if len(tokenRows) == 0 {
						return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:0.84rem;color:var(--muted-fg)")), gosx.Text("No active agent tokens minted yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(tokenRows...)))
				}(),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/user/agent-tokens")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Token Name")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "claude-agent-relay"), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Scopes (comma-separated)")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "scopes:csv"), gosx.Attr("value", "read,write"), gosx.Attr("class", "input"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Mint Agent Token")),
				),
			),

			// Profile Update
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.85rem;font-size:1.05rem")), gosx.Text("Profile")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PATCH"), gosx.Attr("data-endpoint", "/api/v1/user"), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Username")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "username"), gosx.Attr("value", user.Username), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Email")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "email"), gosx.Attr("name", "email"), gosx.Attr("value", user.Email), gosx.Attr("class", "input"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Save Profile")),
				),
			),
		),

		// Signing Keys (PQC ML-DSA-65 + SSH)
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
			gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text(fmt.Sprintf("PQC & SSH Signing Keys (%d)", len(sshKeys)))),
			func() gosx.Node {
				if len(keyRows) == 0 {
					return gosx.El("p", gosx.Attrs(gosx.Attr("style", "font-size:0.84rem;color:var(--muted-fg);margin:0")), gosx.Text("No signing keys registered yet. Generate a PQC key above or upload a graft-pqc-ed25519-mldsa65 / ssh-ed25519 public key below."))
				}
				return gosx.El("div", gosx.Attrs(gosx.Attr("class", "table-scroll")),
					gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(keyRows...))),
				)
			}(),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/user/ssh-keys"), gosx.Attr("data-redirect", "reload")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Key Title")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "work-laptop-pqc"), gosx.Attr("class", "input"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Public Key (graft-pqc-ed25519-mldsa65 or ssh-ed25519)")),
					gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "public_key"), gosx.Attr("required", "true"), gosx.Attr("rows", "3"), gosx.Attr("placeholder", "graft-pqc-ed25519-mldsa65 AAAA...  or  ssh-ed25519 AAAA..."), gosx.Attr("class", "textarea mono"))),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Add Public Key")),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Settings", User: user}, body)
}

func (u *UI) pageGlobalInbox(ctx *server.Context, kind string) gosx.Node {
	user, unauth, ok := u.requireSignedInNode(ctx, strings.Title(kind))
	if !ok {
		return unauth
	}
	var repos []models.Repository
	if u.deps.DB != nil {
		repos, _ = u.deps.DB.ListUserRepositories(ctx.Request.Context(), user.ID)
	}
	var rows []gosx.Node
	for _, repo := range repos {
		owner := nonEmpty(repo.OwnerName, user.Username)
		if kind == "pulls" && u.deps.PRSvc != nil {
			prs, _ := u.deps.PRSvc.List(ctx.Request.Context(), repo.ID, "open", 1, 20)
			for _, pr := range prs {
				rows = append(rows, gosx.El("tr",
					gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/%s/%s/pulls/%d", owner, repo.Name, pr.Number)), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text(fmt.Sprintf("%s/%s #%d · %s", owner, repo.Name, pr.Number, pr.Title)))),
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text(pr.State))),
					gosx.El("td", gosx.Text(relativeTime(pr.CreatedAt))),
				))
			}
		} else if kind == "issues" && u.deps.IssueSvc != nil {
			issues, _ := u.deps.IssueSvc.List(ctx.Request.Context(), repo.ID, "open", 1, 20)
			for _, iss := range issues {
				rows = append(rows, gosx.El("tr",
					gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/%s/%s/issues/%d", owner, repo.Name, iss.Number)), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text(fmt.Sprintf("%s/%s #%d · %s", owner, repo.Name, iss.Number, iss.Title)))),
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(iss.State))),
					gosx.El("td", gosx.Text(relativeTime(iss.CreatedAt))),
				))
			}
		}
	}

	title := "Pull Requests"
	if kind == "issues" {
		title = "Issues"
	}
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 1.25rem")), gosx.Text("Your "+title)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			func() gosx.Node {
				if len(rows) == 0 {
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gsxEmptyState("No open "+strings.ToLower(title), "Nothing open across your repositories.", "Go to Dashboard", "/dashboard"))
				}
				return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
			}(),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: title, User: user}, body)
}

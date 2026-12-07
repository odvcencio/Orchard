package email

import (
	"context"
	"fmt"
	"html"
)

const brandColor = "#22c55e"

func baseLayout(title, preheader, body string) string {
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title>
</head>
<body style="margin:0;padding:0;background-color:#0a0a0a;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;">
<!-- Preheader text (visible in email client previews, hidden in body) -->
<div style="display:none;max-height:0;overflow:hidden;mso-hide:all;">%s</div>
<div style="display:none;max-height:0;overflow:hidden;mso-hide:all;">&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;&nbsp;&zwnj;</div>
<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" style="background-color:#0a0a0a;">
<tr><td align="center" style="padding:40px 20px;">
<table role="presentation" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%%;">

<!-- Logo -->
<tr><td style="padding-bottom:32px;text-align:center;">
<span style="font-size:28px;font-weight:700;color:#ffffff;letter-spacing:-0.5px;">Orchard</span>
</td></tr>

<!-- Card -->
<tr><td style="background-color:#141414;border:1px solid #262626;border-radius:12px;padding:40px;">
%s
</td></tr>

<!-- Footer -->
<tr><td style="padding-top:32px;text-align:center;">
<p style="margin:0 0 8px;font-size:13px;color:#525252;">
Structural code hosting for teams and AI agents
</p>
<p style="margin:0;font-size:12px;color:#404040;">
<a href="https://orchard.m31labs.dev/docs" style="color:#525252;text-decoration:underline;">Docs</a>
&nbsp;&middot;&nbsp;
<a href="https://orchard.m31labs.dev/explore" style="color:#525252;text-decoration:underline;">Explore</a>
&nbsp;&middot;&nbsp;
<a href="https://orchard.m31labs.dev" style="color:#525252;text-decoration:underline;">orchard.m31labs.dev</a>
</p>
<p style="margin:0;font-size:12px;line-height:20px;color:#666;">
<a href="https://orchard.m31labs.dev/settings" style="color:#888;text-decoration:underline;">Manage email preferences</a>
</p>
</td></tr>

</table>
</td></tr>
</table>
</body>
</html>`, title, preheader, body)
}

func button(href, label string) string {
	return fmt.Sprintf(`<table role="presentation" cellpadding="0" cellspacing="0" style="margin:28px auto;">
<tr><td style="background-color:%s;border-radius:8px;">
<a href="%s" target="_blank" style="display:inline-block;padding:14px 32px;font-size:15px;font-weight:600;color:#000000;text-decoration:none;">%s</a>
</td></tr>
</table>`, brandColor, href, label)
}

// plainText builds a plain text alternative for an email.
func plainText(subject, body, ctaURL string) string {
	txt := subject + "\n\n" + body
	if ctaURL != "" {
		txt += "\n\n" + ctaURL
	}
	txt += "\n\n---\nOrchard - Code hosting that understands your code\nhttps://orchard.m31labs.dev\n"
	return txt
}

// MagicLink sends a login magic link email.
func (s *Service) MagicLink(ctx context.Context, to, loginURL string) error {
	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">Sign in to Orchard</h1>
<p style="margin:0 0 24px;font-size:15px;line-height:1.6;color:#a3a3a3;">
Click the button below to securely sign in to your account.
</p>
%s
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="margin-top:8px;">
<tr><td style="background-color:#1a1a1a;border:1px solid #262626;border-radius:8px;padding:12px 16px;text-align:center;">
<p style="margin:0;font-size:13px;color:#a3a3a3;">
&#128274; This link expires in <strong style="color:#ffffff;">15 minutes</strong> and can only be used once.
</p>
</td></tr>
</table>
<p style="margin:20px 0 0;font-size:13px;line-height:1.5;color:#525252;">
If you didn't request this email, you can safely ignore it. No action is needed.
</p>
`, button(loginURL, "Sign In"))

	text := plainText("Sign in to Orchard",
		"Click the link below to securely sign in to your account.\nThis link expires in 15 minutes and can only be used once.",
		loginURL)
	return s.Send(ctx, to, "Sign in to Orchard", baseLayout("Sign in to Orchard", "Your sign-in link for Orchard is ready", body), text)
}

// Welcome sends a post-signup welcome email.
func (s *Service) Welcome(ctx context.Context, to, username string) error {
	stepNumber := func(n string) string {
		return fmt.Sprintf(`<td style="width:32px;vertical-align:top;padding-top:2px;">
<table role="presentation" cellpadding="0" cellspacing="0"><tr>
<td style="width:28px;height:28px;background-color:%s;border-radius:50%%;text-align:center;vertical-align:middle;">
<span style="font-size:13px;font-weight:700;color:#000000;line-height:28px;">%s</span>
</td></tr></table></td>`, brandColor, n)
	}

	codeStyle := `background:#1a1a1a;border:1px solid #262626;padding:3px 8px;border-radius:4px;font-size:12px;color:#e5e5e5;font-family:'SF Mono',SFMono-Regular,Consolas,'Liberation Mono',Menlo,monospace;`

	safeUsername := html.EscapeString(username)
	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">Welcome to Orchard, %s</h1>
<p style="margin:0 0 24px;font-size:15px;line-height:1.6;color:#a3a3a3;">
You're in. Here's how to get started in four steps.
</p>

<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%">
<tr>
%s
<td style="padding:14px 0 14px 12px;border-bottom:1px solid #262626;vertical-align:top;">
<p style="margin:0 0 4px;font-size:14px;color:#ffffff;font-weight:600;">Install graft</p>
<p style="margin:0;font-size:13px;line-height:1.5;color:#a3a3a3;">
Install the structural VCS client from <a href="https://m31labs.dev/graft/releases" style="color:%s;text-decoration:underline;">releases</a> or run:
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="margin-top:8px;">
<tr><td style="background:#1a1a1a;border:1px solid #262626;border-radius:6px;padding:10px 14px;">
<code style="font-size:12px;color:#e5e5e5;font-family:'SF Mono',SFMono-Regular,Consolas,'Liberation Mono',Menlo,monospace;word-break:break-all;">go install github.com/odvcencio/graft/cmd/graft@latest</code>
</td></tr></table>
</td>
</tr>
<tr>
%s
<td style="padding:14px 0 14px 12px;border-bottom:1px solid #262626;vertical-align:top;">
<p style="margin:0 0 4px;font-size:14px;color:#ffffff;font-weight:600;">Authenticate</p>
<p style="margin:0;font-size:13px;line-height:1.5;color:#a3a3a3;">
Run <code style="%s">graft auth setup</code> to connect graft to your Orchard account.
</p>
</td>
</tr>
<tr>
%s
<td style="padding:14px 0 14px 12px;border-bottom:1px solid #262626;vertical-align:top;">
<p style="margin:0 0 4px;font-size:14px;color:#ffffff;font-weight:600;">Push your first repo</p>
<p style="margin:0;font-size:13px;line-height:1.5;color:#a3a3a3;">
<code style="%s">graft publish</code> creates the repo on Orchard and pushes in one command.
</p>
</td>
</tr>
<tr>
%s
<td style="padding:14px 0 14px 12px;vertical-align:top;">
<p style="margin:0 0 4px;font-size:14px;color:#ffffff;font-weight:600;">Connect AI agents</p>
<p style="margin:0;font-size:13px;line-height:1.5;color:#a3a3a3;">
Create an agent token and add Orchard as an MCP server. Your agents get 29 entity-aware tools.
</p>
</td>
</tr>
</table>

%s

<!-- What makes Orchard different -->
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="margin-top:8px;border-top:1px solid #262626;">
<tr><td style="padding-top:24px;">
<p style="margin:0 0 12px;font-size:13px;font-weight:600;color:#525252;text-transform:uppercase;letter-spacing:0.5px;">What makes Orchard different</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%">
<tr><td style="padding:6px 0;font-size:13px;line-height:1.5;color:#a3a3a3;">
<span style="color:%s;">&#9679;</span>&nbsp; <strong style="color:#d4d4d4;">Structural diffs</strong> &#8212; diffs that understand functions, types, and declarations, not just lines
</td></tr>
<tr><td style="padding:6px 0;font-size:13px;line-height:1.5;color:#a3a3a3;">
<span style="color:%s;">&#9679;</span>&nbsp; <strong style="color:#d4d4d4;">Entity-aware code intelligence</strong> &#8212; navigate and search by symbols, call graphs, and dependencies
</td></tr>
<tr><td style="padding:6px 0;font-size:13px;line-height:1.5;color:#a3a3a3;">
<span style="color:%s;">&#9679;</span>&nbsp; <strong style="color:#d4d4d4;">AI-native workflows</strong> &#8212; built from the ground up for agents to read, write, and review code
</td></tr>
</table>
</td></tr>
</table>
`, safeUsername,
		stepNumber("1"), brandColor,
		stepNumber("2"), codeStyle,
		stepNumber("3"), codeStyle,
		stepNumber("4"),
		button("https://orchard.m31labs.dev/dashboard", "Go to Dashboard"),
		brandColor, brandColor, brandColor)

	text := plainText(fmt.Sprintf("Welcome to Orchard, %s", username),
		"You're in. Here's how to get started:\n1. Install graft\n2. Run graft auth setup\n3. Push your first repo with graft publish\n4. Connect AI agents with an agent token",
		"https://orchard.m31labs.dev/dashboard")
	return s.Send(ctx, to, fmt.Sprintf("Welcome to Orchard, %s", username), baseLayout("Welcome to Orchard", "Get started with structural code hosting in 4 steps", body), text)
}

// PROpened notifies a repo maintainer that a new pull request was opened.
func (s *Service) PROpened(ctx context.Context, to, repoFullName, prTitle string, prNumber int, prAuthor, prURL string) error {
	safePRAuthor := html.EscapeString(prAuthor)
	safeRepoFullName := html.EscapeString(repoFullName)
	safePRTitle := html.EscapeString(prTitle)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">New pull request</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
<strong style="color:#ffffff;">%s</strong> opened a PR in <span style="color:%s;font-weight:500;">%s</span>:
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="background:#1a1a1a;border:1px solid #262626;border-radius:8px;">
<tr><td style="padding:16px;">
<p style="margin:0;font-size:15px;color:#ffffff;font-weight:600;">%s <span style="color:#525252;font-weight:400;">#%d</span></p>
</td></tr>
</table>
%s
<p style="margin:0 0 16px;font-size:13px;color:#525252;">
Orchard shows structural diffs and entity impact analysis inline &#8212; see exactly which functions and callers are affected.
</p>
<p style="margin:0;font-size:12px;color:#404040;">
You received this because you are a maintainer of %s.
</p>
`, safePRAuthor, brandColor, safeRepoFullName, safePRTitle, prNumber, button(prURL, "Review Pull Request"), safeRepoFullName)

	subject := fmt.Sprintf("[%s] PR #%d: %s", repoFullName, prNumber, prTitle)
	preheader := fmt.Sprintf("%s opened PR #%d: %s", prAuthor, prNumber, prTitle)
	text := plainText(subject,
		fmt.Sprintf("%s opened a pull request in %s:\n%s #%d", prAuthor, repoFullName, prTitle, prNumber),
		prURL)
	return s.Send(ctx, to, subject, baseLayout("New Pull Request", preheader, body), text)
}

// PRComment notifies the PR author about a new comment.
func (s *Service) PRComment(ctx context.Context, to, repoFullName, prTitle string, prNumber int, commenter, commentBody, prURL string) error {
	// Truncate comment body for email preview.
	preview := commentBody
	if len(preview) > 200 {
		preview = preview[:200] + "..."
	}

	safeCommenter := html.EscapeString(commenter)
	safeRepoFullName := html.EscapeString(repoFullName)
	safePreview := html.EscapeString(preview)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">New comment</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
<strong style="color:#ffffff;">%s</strong> commented on <span style="color:%s;font-weight:500;">%s</span> <span style="color:#525252;">#%d</span>:
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="background:#1a1a1a;border-radius:8px;">
<tr>
<td style="width:3px;background-color:#333333;border-radius:3px 0 0 3px;"></td>
<td style="padding:14px 16px;">
<p style="margin:0;font-size:14px;line-height:1.6;color:#a3a3a3;overflow:hidden;">%s</p>
</td>
</tr>
</table>
%s
<p style="margin:0;font-size:12px;color:#404040;">
You received this because you are the author of this pull request.
</p>
`, safeCommenter, brandColor, safeRepoFullName, prNumber, safePreview, button(prURL, "View Conversation"))

	subject := fmt.Sprintf("Re: [%s] PR #%d: %s", repoFullName, prNumber, prTitle)
	preheader := fmt.Sprintf("%s commented: %s", commenter, preview)
	if len(preheader) > 100 {
		preheader = preheader[:100] + "..."
	}
	text := plainText(subject,
		fmt.Sprintf("%s commented on %s #%d:\n\n%s", commenter, repoFullName, prNumber, preview),
		prURL)
	return s.Send(ctx, to, subject, baseLayout("New Comment", preheader, body), text)
}

// PRReview notifies the PR author about a review.
func (s *Service) PRReview(ctx context.Context, to, repoFullName, prTitle string, prNumber int, reviewer, state, prURL string) error {
	var stateLabel, stateColor, stateIcon string
	switch state {
	case "approved":
		stateLabel = "approved"
		stateColor = brandColor
		stateIcon = "&#10003;" // checkmark
	case "changes_requested":
		stateLabel = "requested changes on"
		stateColor = "#ef4444"
		stateIcon = "&#10005;" // x mark
	default:
		stateLabel = "reviewed"
		stateColor = "#a3a3a3"
		stateIcon = "&#9679;" // bullet
	}

	safeReviewer := html.EscapeString(reviewer)
	safeRepoFullName := html.EscapeString(repoFullName)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">Pull request review</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
<strong style="color:#ffffff;">%s</strong> %s <span style="color:%s;font-weight:500;">%s</span> <span style="color:#525252;">#%d</span>
</p>
<table role="presentation" cellpadding="0" cellspacing="0" style="margin-bottom:8px;">
<tr><td style="background-color:%s;border-radius:20px;padding:6px 16px;">
<span style="font-size:13px;font-weight:600;color:#000000;">%s %s</span>
</td></tr>
</table>
%s
<p style="margin:0;font-size:12px;color:#404040;">
You received this because you are the author of this pull request.
</p>
`, safeReviewer, stateLabel, brandColor, safeRepoFullName, prNumber, stateColor, stateIcon, stateLabel, button(prURL, "View Review"))

	subject := fmt.Sprintf("Re: [%s] PR #%d: %s", repoFullName, prNumber, prTitle)
	preheader := fmt.Sprintf("%s %s %s #%d", reviewer, stateLabel, repoFullName, prNumber)
	text := plainText(subject,
		fmt.Sprintf("%s %s %s #%d", reviewer, stateLabel, repoFullName, prNumber),
		prURL)
	return s.Send(ctx, to, subject, baseLayout("PR Review", preheader, body), text)
}

// IssueComment notifies the issue author about a new comment.
func (s *Service) IssueComment(ctx context.Context, to, repoFullName, issueTitle string, issueNumber int, commenter, commentBody, issueURL string) error {
	preview := commentBody
	if len(preview) > 200 {
		preview = preview[:200] + "..."
	}

	safeCommenter := html.EscapeString(commenter)
	safeRepoFullName := html.EscapeString(repoFullName)
	safePreview := html.EscapeString(preview)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">New comment</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
<strong style="color:#ffffff;">%s</strong> commented on <span style="color:%s;font-weight:500;">%s</span> <span style="color:#525252;">#%d</span>:
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="background:#1a1a1a;border-radius:8px;">
<tr>
<td style="width:3px;background-color:#333333;border-radius:3px 0 0 3px;"></td>
<td style="padding:14px 16px;">
<p style="margin:0;font-size:14px;line-height:1.6;color:#a3a3a3;overflow:hidden;">%s</p>
</td>
</tr>
</table>
%s
<p style="margin:0;font-size:12px;color:#404040;">
You received this because you are the author of this issue.
</p>
`, safeCommenter, brandColor, safeRepoFullName, issueNumber, safePreview, button(issueURL, "View Issue"))

	subject := fmt.Sprintf("Re: [%s] Issue #%d: %s", repoFullName, issueNumber, issueTitle)
	preheader := fmt.Sprintf("%s commented: %s", commenter, preview)
	if len(preheader) > 100 {
		preheader = preheader[:100] + "..."
	}
	text := plainText(subject,
		fmt.Sprintf("%s commented on %s #%d:\n\n%s", commenter, repoFullName, issueNumber, preview),
		issueURL)
	return s.Send(ctx, to, subject, baseLayout("New Comment", preheader, body), text)
}

// SecurityTokenCreated notifies a user that a new agent token was created for their account.
func (s *Service) SecurityTokenCreated(ctx context.Context, to, tokenName, agentType, scope, settingsURL string) error {
	safeTokenName := html.EscapeString(tokenName)
	safeAgentType := html.EscapeString(agentType)
	safeScope := html.EscapeString(scope)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">Security alert</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
A new agent token was created for your account.
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="background:#1a1a1a;border:1px solid #262626;border-radius:8px;">
<tr><td style="padding:16px;">
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%">
<tr><td style="padding:4px 0;">
<span style="font-size:13px;color:#525252;">Name</span>
</td><td style="padding:4px 0;">
<span style="font-size:14px;color:#ffffff;font-weight:600;">%s</span>
</td></tr>
<tr><td style="padding:4px 0;">
<span style="font-size:13px;color:#525252;">Agent type</span>
</td><td style="padding:4px 0;">
<span style="font-size:14px;color:#ffffff;">%s</span>
</td></tr>
<tr><td style="padding:4px 0;">
<span style="font-size:13px;color:#525252;">Scope</span>
</td><td style="padding:4px 0;">
<span style="font-size:14px;color:#ffffff;">%s</span>
</td></tr>
</table>
</td></tr>
</table>
%s
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="margin-top:8px;">
<tr><td style="background-color:#1a1a1a;border:1px solid #262626;border-radius:8px;padding:12px 16px;text-align:center;">
<p style="margin:0;font-size:13px;color:#a3a3a3;">
&#128274; If you did not create this token, revoke it immediately from your <a href="%s" style="color:%s;text-decoration:underline;">token settings</a>.
</p>
</td></tr>
</table>
<p style="margin:20px 0 0;font-size:12px;color:#404040;">
You received this because an agent token was created for your Orchard account.
</p>
`, safeTokenName, safeAgentType, safeScope, button(settingsURL, "Review Agent Tokens"), settingsURL, brandColor)

	subject := "[Orchard] New agent token created"
	preheader := fmt.Sprintf("A new agent token %q was created for your account", tokenName)
	text := plainText(subject,
		fmt.Sprintf("A new agent token was created for your account.\n\nName: %s\nAgent type: %s\nScope: %s\n\nIf you did not create this token, revoke it immediately.", tokenName, agentType, scope),
		settingsURL)
	return s.Send(ctx, to, subject, baseLayout("Security Alert", preheader, body), text)
}

// IssueOpened notifies repo maintainers about a new issue.
func (s *Service) IssueOpened(ctx context.Context, to, repoFullName, issueTitle string, issueNumber int, author, issueURL string) error {
	safeAuthor := html.EscapeString(author)
	safeRepoFullName := html.EscapeString(repoFullName)
	safeIssueTitle := html.EscapeString(issueTitle)

	body := fmt.Sprintf(`
<h1 style="margin:0 0 16px;font-size:22px;font-weight:600;color:#ffffff;">New issue</h1>
<p style="margin:0 0 20px;font-size:15px;line-height:1.6;color:#a3a3a3;">
<strong style="color:#ffffff;">%s</strong> opened an issue in <span style="color:%s;font-weight:500;">%s</span>:
</p>
<table role="presentation" cellpadding="0" cellspacing="0" width="100%%%%" style="background:#1a1a1a;border:1px solid #262626;border-radius:8px;">
<tr><td style="padding:16px;">
<p style="margin:0;font-size:15px;color:#ffffff;font-weight:600;">%s <span style="color:#525252;font-weight:400;">#%d</span></p>
</td></tr>
</table>
%s
<p style="margin:0;font-size:12px;color:#404040;">
You received this because you are a maintainer of %s.
</p>
`, safeAuthor, brandColor, safeRepoFullName, safeIssueTitle, issueNumber, button(issueURL, "View Issue"), safeRepoFullName)

	subject := fmt.Sprintf("[%s] Issue #%d: %s", repoFullName, issueNumber, issueTitle)
	preheader := fmt.Sprintf("%s opened issue #%d: %s", author, issueNumber, issueTitle)
	text := plainText(subject,
		fmt.Sprintf("%s opened an issue in %s:\n%s #%d", author, repoFullName, issueTitle, issueNumber),
		issueURL)
	return s.Send(ctx, to, subject, baseLayout("New Issue", preheader, body), text)
}

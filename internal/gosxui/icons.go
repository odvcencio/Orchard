package gosxui

import "m31labs.dev/gosx"

// Crisp 14px–16px inline SVGs using currentColor so icons render identically
// across Linux, macOS, and Windows in both Light and Dark themes with zero font loads.

const (
	svgFolderHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon svg-folder" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M1.75 3.5A1.25 1.25 0 0 1 3 2.25h3.15c.36 0 .7.16.93.44l.87 1.06H13A1.25 1.25 0 0 1 14.25 5v7.25A1.25 1.25 0 0 1 13 13.5H3a1.25 1.25 0 0 1-1.25-1.25V3.5Z" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round"/></svg>`
	svgFileHTML   = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon svg-file" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M3.5 2.25A1 1 0 0 1 4.5 1.25h4.8l3.2 3.2v9.3a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1v-11.5Z" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round"/><path d="M9 1.5v3.25h3.25" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round"/></svg>`
	svgShieldHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M8 1.5 2.5 3.75v3.8c0 3.45 2.32 6.08 5.5 6.95 3.18-.87 5.5-3.5 5.5-6.95v-3.8L8 1.5Z" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round"/><path d="m5.75 8.1 1.55 1.55 3.05-3.15" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"/></svg>`
	svgThemeHTML  = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><circle cx="8" cy="8" r="3.1" stroke="currentColor" stroke-width="1.35"/><path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M12.6 3.4l-1.1 1.1M4.5 11.5l-1.1 1.1" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"/></svg>`
	svgKeysHTML   = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><rect x="1.5" y="3.25" width="13" height="9.5" rx="2" stroke="currentColor" stroke-width="1.3"/><path d="M4.25 6.5h1M7.5 6.5h1M10.75 6.5h1M5 9.75h6" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"/></svg>`
	svgBranchHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><circle cx="4.5" cy="3.5" r="1.5" stroke="currentColor" stroke-width="1.3"/><circle cx="11.5" cy="5" r="1.5" stroke="currentColor" stroke-width="1.3"/><circle cx="4.5" cy="12.5" r="1.5" stroke="currentColor" stroke-width="1.3"/><path d="M4.5 5v6M11.5 6.5c0 2.5-1.5 3.5-7 4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"/></svg>`
	svgMenuHTML   = `<svg xmlns="http://www.w3.org/2000/svg" width="18" height="18" class="svg-icon" viewBox="0 0 18 18" fill="none" aria-hidden="true"><path d="M2.75 4.75h12.5M2.75 9h12.5M2.75 13.25h12.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/></svg>`
	svgKeyHTML    = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><circle cx="5.75" cy="6.25" r="3.25" stroke="currentColor" stroke-width="1.35"/><path d="M8.1 8.6 14 14.5M11.25 11.75l1.6-1.6M12.75 13.25l1.5-1.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"/></svg>`
	svgGitHubHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" class="svg-icon" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M8 0.5A7.5 7.5 0 0 0 5.63 15.12c.38.07.52-.16.52-.36v-1.28c-2.1.46-2.54-1.01-2.54-1.01-.34-.87-.84-1.1-.84-1.1-.69-.47.05-.46.05-.46.76.05 1.16.78 1.16.78.68 1.16 1.78.83 2.21.63.07-.49.26-.83.48-1.02-1.68-.19-3.44-.84-3.44-3.73 0-.82.3-1.5.78-2.03-.08-.19-.34-.96.07-2 0 0 .64-.2 2.09.78a7.28 7.28 0 0 1 3.8 0c1.45-.98 2.09-.78 2.09-.78.41 1.04.15 1.81.07 2 .49.53.78 1.21.78 2.03 0 2.9-1.76 3.54-3.45 3.72.27.23.51.7.51 1.4v2.08c0 .2.14.44.52.36A7.5 7.5 0 0 0 8 0.5Z"/></svg>`
	svgGoogleHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M14.4 8.18c0-.48-.04-.94-.12-1.38H8v2.62h3.59a3.07 3.07 0 0 1-1.33 2.02v1.68h2.15c1.26-1.16 1.99-2.87 1.99-4.94Z" fill="#4285F4"/><path d="M8 14.7c1.8 0 3.31-.6 4.41-1.62l-2.15-1.68c-.6.4-1.36.64-2.26.64-1.74 0-3.21-1.17-3.74-2.75H2.04v1.73A6.68 6.68 0 0 0 8 14.7Z" fill="#34A853"/><path d="M4.26 9.29A4.02 4.02 0 0 1 4.05 8c0-.45.08-.88.21-1.29V4.98H2.04A6.68 6.68 0 0 0 1.33 8c0 1.08.26 2.1.71 3.02l2.22-1.73Z" fill="#FBBC05"/><path d="M8 3.96c.98 0 1.86.34 2.55 1l1.91-1.91C11.3 1.97 9.8 1.3 8 1.3a6.68 6.68 0 0 0-5.96 3.68l2.22 1.73C4.79 5.13 6.26 3.96 8 3.96Z" fill="#EA4335"/></svg>`
	svgSSOHtml    = `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" class="svg-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true"><rect x="2.5" y="7" width="11" height="7" rx="1.75" stroke="currentColor" stroke-width="1.35"/><path d="M5 7V5a3 3 0 0 1 6 0v2" stroke="currentColor" stroke-width="1.35" stroke-linecap="round"/></svg>`
)

func iconFolder() gosx.Node  { return gosx.RawHTML(svgFolderHTML) }
func iconFile() gosx.Node    { return gosx.RawHTML(svgFileHTML) }
func iconShield() gosx.Node  { return gosx.RawHTML(svgShieldHTML) }
func iconTheme() gosx.Node   { return gosx.RawHTML(svgThemeHTML) }
func iconKeys() gosx.Node    { return gosx.RawHTML(svgKeysHTML) }
func iconBranch() gosx.Node  { return gosx.RawHTML(svgBranchHTML) }
func iconMenu() gosx.Node    { return gosx.RawHTML(svgMenuHTML) }
func iconPasskey() gosx.Node { return gosx.RawHTML(svgKeyHTML) }
func iconOAuthProvider(id string) gosx.Node {
	switch id {
	case "github":
		return gosx.RawHTML(svgGitHubHTML)
	case "google":
		return gosx.RawHTML(svgGoogleHTML)
	default:
		return gosx.RawHTML(svgSSOHtml)
	}
}

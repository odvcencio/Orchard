package api

import "net/http"

func parsePagination(r *http.Request, defaultPerPage, maxPerPage int) (page, perPage int) {
	page = parsePositiveInt(r.URL.Query().Get("page"), 1)
	perPage = parsePositiveInt(r.URL.Query().Get("per_page"), defaultPerPage)
	if perPage > maxPerPage {
		perPage = maxPerPage
	}
	return page, perPage
}

func parsePositiveInt(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	const maxSafe = 1_000_000
	var n int
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return fallback
		}
		n = n*10 + int(ch-'0')
		if n > maxSafe {
			return fallback
		}
	}
	if n <= 0 {
		return fallback
	}
	return n
}

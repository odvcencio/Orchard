package gosxui

import (
	"github.com/odvcencio/orchard/internal/gosxui/components"
	"m31labs.dev/gosx"
)

//go:generate sh -c "gosx compile gsxsrc/chrome.gsx > components/chrome_gsx.go"

func gsxHeroPill(label string) gosx.Node {
	return components.HeroPill(components.HeroPillProps{Label: label})
}

func gsxFeatureCard(badge, title, description, accent string) gosx.Node {
	return components.FeatureCard(components.FeatureCardProps{
		Badge:       badge,
		Title:       title,
		Description: description,
		Accent:      accent,
	})
}

func gsxMetricTile(label, value, hint string) gosx.Node {
	return components.MetricTile(components.MetricTileProps{
		Label: label,
		Value: value,
		Hint:  hint,
	})
}

func gsxEmptyState(title, description, actionLabel, actionHref string) gosx.Node {
	return components.EmptyState(components.EmptyStateProps{
		Title:       title,
		Description: description,
		ActionLabel: actionLabel,
		ActionHref:  actionHref,
	})
}

func gsxFooterChrome(version string, hostedMode bool) gosx.Node {
	if hostedMode {
		return components.FooterChrome(components.FooterChromeProps{Version: version})
	}
	return components.SelfHostedFooterChrome(components.FooterChromeProps{Version: version})
}

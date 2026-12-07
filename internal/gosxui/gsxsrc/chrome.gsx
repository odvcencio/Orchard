package components

type HeroPillProps struct {
	Label string
}

component HeroPill(props: HeroPillProps) {
	return <div class="hero-pill">
		<span class="hero-pill-dot" />
		<span>{props.Label}</span>
	</div>
}

type FeatureCardProps struct {
	Badge       string
	Title       string
	Description string
	Accent      string
}

component FeatureCard(props: FeatureCardProps) {
	return <article class="feature-card" data-accent={props.Accent}>
		<div class="feature-badge">{props.Badge}</div>
		<h3 class="feature-title">{props.Title}</h3>
		<p class="feature-desc">{props.Description}</p>
	</article>
}

type MetricTileProps struct {
	Label string
	Value string
	Hint  string
}

component MetricTile(props: MetricTileProps) {
	return <div class="metric-tile">
		<div class="metric-label">{props.Label}</div>
		<div class="metric-value">{props.Value}</div>
		<div class="metric-hint">{props.Hint}</div>
	</div>
}

type EmptyStateProps struct {
	Title       string
	Description string
	ActionLabel string
	ActionHref  string
}

component EmptyState(props: EmptyStateProps) {
	return <div class="empty-state">
		<h3 class="empty-title">{props.Title}</h3>
		<p class="empty-desc">{props.Description}</p>
		<a class="btn btn-primary" href={props.ActionHref}>{props.ActionLabel}</a>
	</div>
}

type FooterChromeProps struct {
	Version string
}

component FooterChrome(props: FooterChromeProps) {
	return <footer class="site-footer">
		<div class="container footer-inner">
			<div class="footer-brand">
				<span class="brand-mark-dot" />
				<span class="footer-brand-name">Orchard</span>
				<span class="footer-meta">{props.Version}</span>
			</div>
			<nav class="footer-links" aria-label="Footer navigation">
				<a href="/explore">Explore</a>
				<a href="/docs">Docs</a>
				<a href="/docs/self-host">Self-Host</a>
				<a href="/docs/migrate">Migrate from Git</a>
				<a href="/docs/languages">Grammars</a>
				<a href="/docs/mcp">MCP & Agents</a>
				<a href="/pricing">Pricing</a>
				<a href="https://github.com/odvcencio/Orchard" target="_blank" rel="noopener noreferrer">Source</a>
			</nav>
		</div>
	</footer>
}

component SelfHostedFooterChrome(props: FooterChromeProps) {
	return <footer class="site-footer">
		<div class="container footer-inner">
			<div class="footer-brand">
				<span class="brand-mark-dot" />
				<span class="footer-brand-name">Orchard</span>
				<span class="footer-meta">{props.Version}</span>
			</div>
			<nav class="footer-links" aria-label="Footer navigation">
				<a href="/explore">Explore</a>
				<a href="/docs">Docs</a>
				<a href="/docs/migrate">Migrate from Git</a>
				<a href="/docs/languages">Grammars</a>
				<a href="/docs/mcp">MCP & Agents</a>
				<a href="https://github.com/odvcencio/Orchard" target="_blank" rel="noopener noreferrer">Source</a>
			</nav>
		</div>
	</footer>
}

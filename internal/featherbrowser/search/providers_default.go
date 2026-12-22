package search

// NewDefaultProviders returns the initial set of reliable, permitted, free and
// keyless search providers:
//   - wikipedia: Wikimedia MediaWiki API (general, docs, documentation, academic)
//   - wikinews: Wikimedia MediaWiki API (news)
//   - github: GitHub REST repository search (code/repositories; keyless)
//   - stackexchange: Stack Exchange API (code, docs/documentation; keyless)
//   - freeserp: FreeSerp Global keyless web index (general)
//   - tavily: Tavily official keyless web search mode (general, news)
func NewDefaultProviders(client HTTPDoer) []Provider {
	return []Provider{
		NewWikipediaProvider(client),
		NewWikinewsProvider(client),
		NewGitHubProvider(client),
		NewStackExchangeProvider(client),
		NewFreeSerpProvider(client),
		NewTavilyProvider(client),
	}
}

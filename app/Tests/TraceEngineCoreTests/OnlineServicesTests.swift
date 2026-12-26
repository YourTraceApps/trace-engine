import Testing
@testable import TraceEngineCore

@Test func recommendsNewestPreferredModel() {
    let anthropic = ["claude-haiku-4-5", "claude-opus-4-1", "claude-sonnet-4-5", "claude-sonnet-5-5"]
    #expect(OnlineService.anthropic.recommend(anthropic) == "claude-sonnet-5-5")
    let openai = ["gpt-4o", "gpt-5-mini", "gpt-5.5", "gpt-5", "o3"]
    #expect(OnlineService.openai.recommend(openai) == "gpt-5.5")
    #expect(OnlineService.openai.recommend(["something-else"]) == "something-else")
    #expect(OnlineService.openai.recommend([]) == nil)
}

@Test func savedServiceComesBack() {
    #expect(OnlineService.saved(id: "google", baseURL: "")?.name == "Google")
    #expect(OnlineService.saved(id: "other", baseURL: "https://x.test/v1")?.baseURL == "https://x.test/v1")
    #expect(OnlineService.saved(id: "", baseURL: "") == nil)
}

@Test func plansNeedNoKeyAndComeBack() {
    #expect(OnlineService.claudePlan.isPlan && OnlineService.chatgptPlan.isPlan && !OnlineService.openai.isPlan)
    #expect(OnlineService.saved(id: "claude-code", baseURL: "")?.tool == "Claude Code")
    #expect(CloudSettings(accounts: [CloudAccount(id: "codex", provider: "codex", models: ["default"])]).connected)
    #expect(!CloudSettings(accounts: [CloudAccount(id: "openai", provider: "openai")]).connected)
}

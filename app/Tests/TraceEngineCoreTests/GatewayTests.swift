import Foundation
import Testing
@testable import TraceEngineCore

@Test func decodesGoTimesWithAndWithoutFractions() throws {
    let json = """
    [{"user_code":"TULIP-42","app_name":"Ledger","expires_at":"2026-11-26T21:57:46.123456Z"},
     {"user_code":"MAPLE-10","app_name":"Script","expires_at":"2026-11-26T21:57:46+00:00"}]
    """
    let list = try gatewayDecoder().decode([PendingRequest].self, from: Data(json.utf8))
    #expect(list.map(\.userCode) == ["TULIP-42", "MAPLE-10"])
    #expect(abs(list[0].expiresAt.timeIntervalSince(list[1].expiresAt) - 0.123456) < 0.001)
}

@Test func decodesApps() throws {
    let json = """
    [{"id":"g_1","app_name":"Ledger","created_at":"2026-11-26T21:00:00Z","last_used_at":null,"revoked":false,
      "usage":{"requests":3,"prompt_tokens":120,"completion_tokens":7}}]
    """
    let apps = try gatewayDecoder().decode([ConnectedApp].self, from: Data(json.utf8))
    #expect(apps[0].appName == "Ledger")
    #expect(apps[0].lastUsedAt == nil)
    #expect(apps[0].usage.promptTokens == 120)
}

@Test func decodesStatus() throws {
    let down = try gatewayDecoder().decode(Status.self, from: Data("""
    {"ollama":{"ok":false,"code":"ollama_not_running","message":"The AI engine is not running."},"models":[]}
    """.utf8))
    #expect(down.ollama.ok == false)
    #expect(down.ollama.code == "ollama_not_running")
}

@Test func readsStateFolder() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let folder = StateFolder(url: dir)
    #expect(folder.runFile() == nil)
    #expect(folder.gatewayRunning() == false)

    // Something that answers, as a running gateway does.
    let s = socket(AF_INET, SOCK_STREAM, 0)
    var at = sockaddr_in()
    at.sin_family = sa_family_t(AF_INET)
    at.sin_addr.s_addr = inet_addr("127.0.0.1")
    var size = socklen_t(MemoryLayout<sockaddr_in>.size)
    withUnsafeMutablePointer(to: &at) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { a in
            _ = bind(s, a, size)
            _ = listen(s, 1)
            _ = getsockname(s, a, &size)
        }
    }
    defer { close(s) }
    let port = Int(UInt16(bigEndian: at.sin_port))

    try Data(#"{"port":\#(port),"pid":\#(getpid()),"version":"0.1.0"}"#.utf8).write(to: dir.appendingPathComponent("gateway.json"))
    try Data("s3cret\n".utf8).write(to: dir.appendingPathComponent("admin.secret"))
    #expect(folder.runFile()?.port == port)
    #expect(folder.adminSecret() == "s3cret")
    #expect(folder.gatewayRunning())
}

@Test func usedTextReadsNaturally() {
    let now = Date()
    #expect(usedText(nil, now: now) == "Not used yet")
    #expect(usedText(now.addingTimeInterval(-10), now: now) == "Used just now")
    #expect(usedText(now.addingTimeInterval(-120), now: now).hasPrefix("Used "))
}

@Test func clientWithoutGatewaySaysNotRunning() async {
    let folder = StateFolder(url: FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString))
    await #expect(throws: GatewayError.notRunning) { try await AdminClient(folder: folder).pending() }
}

@Test func modelLinks() {
    let cases: [(String, String?)] = [
        ("https://huggingface.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF", "hf.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF"),
        ("https://huggingface.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF/tree/main", "hf.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF"),
        ("hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M", "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M"),
        ("https://ollama.com/library/llama3.1", "llama3.1"),
        ("https://ollama.com/library/llama3.1:8b", "llama3.1:8b"),
        ("ollama.com/someone/their-model", "someone/their-model"),
        ("llama3.1:8b", "llama3.1:8b"),
        ("https://huggingface.co/unsloth", nil),
        ("not a model; rm -rf", nil),
        ("", nil),
    ]
    for (input, want) in cases {
        #expect(ModelSearch.modelName(fromLink: input) == want, "\(input)")
    }
}

@Test func foundModelFitsAndTitles() {
    let m = FoundModel(repo: "unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", downloads: 1, paramsB: 30.5, trusted: true)
    #expect(m.title == "Qwen3-Coder-30B-A3B-Instruct")
    #expect(m.pullName == "hf.co/unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF")
    #expect(m.fits(memoryGB: 32))
    #expect(!m.fits(memoryGB: 16))
}

@Test func readsGatewayErrorsAndAnswers() throws {
    #expect(errorMessage(Data(#"{"error":{"message":"Type a question first.","code":"missing_prompt"}}"#.utf8)) == "Type a question first.")
    #expect(errorMessage(Data("plain".utf8)) == "plain")
    let a = try JSONDecoder().decode(AdminClient.Answer.self, from: Data(#"{"model":"gemma4:12b","reply":"Lisbon."}"#.utf8))
    #expect(a == AdminClient.Answer(model: "gemma4:12b", reply: "Lisbon."))
}

/// Asks the real running Trace Engine one question. Run with TE_LIVE=1.
@Test(.enabled(if: ProcessInfo.processInfo.environment["TE_LIVE"] == "1"))
func asksTheRunningEngine() async throws {
    let a = try await AdminClient().ask("What is the capital of Portugal? Answer in one word.")
    print("live answer from \(a.model): \(a.reply)")
    #expect(a.reply.localizedCaseInsensitiveContains("lisbon") || a.reply.localizedCaseInsensitiveContains("lisboa"))
}

@Test func decodesPool() throws {
    let json = """
    {"self":{"id":"c_me","name":"Studio Mac"},
     "members":[{"id":"c_1","name":"Laptop","addr":"192.168.1.5:9000","added_at":"2026-12-03T10:00:00.5Z"}],
     "join":{"open":true,"code":"4821","from_name":"Laptop","joined":false,"confirmed":false,"until":"2026-12-03T10:05:00Z"}}
    """
    let pool = try gatewayDecoder().decode(PoolState.self, from: Data(json.utf8))
    #expect(pool.selfComputer.name == "Studio Mac")
    #expect(pool.members.map(\.name) == ["Laptop"])
    #expect(pool.join.open && pool.join.code == "4821" && pool.join.fromName == "Laptop")
    #expect(pool.join.until != nil)

    let idle = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},"members":[],
     "join":{"open":false,"code":"","from_name":"","joined":false,"confirmed":false,"until":null}}
    """.utf8))
    #expect(idle.members.isEmpty)
    #expect(idle.join.until == nil)
    #expect(idle.join.open == false)
}

@Test func decodesPoolStatusAndAnswer() throws {
    let json = """
    {"self":{"id":"c_me","name":"Studio Mac"},
     "members":[{"id":"c_1","name":"Laptop","addr":"x","added_at":"2026-12-03T10:00:00Z",
       "status":{"away":false,"busy":1,"models":["qwen3.8:27b"],"memory_gb":32,"gpu":true}},
      {"id":"c_2","name":"Old PC","addr":"y","added_at":"2026-12-03T10:00:00Z","status":null}],
     "join":{"open":false,"code":"","from_name":"","joined":false,"confirmed":false,"until":null},
     "last_answer":{"by":"Laptop","at":"2026-12-05T09:00:00.25Z"},
     "fallback":{"asked":"qwen3.8:27b","using":"gemma4:12b"}}
    """
    let pool = try gatewayDecoder().decode(PoolState.self, from: Data(json.utf8))
    #expect(pool.members[0].status == PoolState.Status(away: false, busy: 1, models: ["qwen3.8:27b"], memoryGB: 32, gpu: true))
    #expect(pool.members[1].status == nil)
    #expect(pool.lastAnswer?.by == "Laptop" && pool.lastAnswer?.at != nil)
    #expect(pool.fallback == PoolState.Fallback(asked: "qwen3.8:27b", using: "gemma4:12b"))

    let quiet = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},"members":[],
     "join":{"open":false,"code":"","from_name":"","joined":false,"confirmed":false,"until":null},
     "last_answer":null,"fallback":null}
    """.utf8))
    #expect(quiet.lastAnswer == nil && quiet.fallback == nil)

    // The lines the menu and the Computers tab show.
    #expect(pool.lastAnswerLine(thisComputer: "This Mac") == "Last answer: Laptop")
    #expect(pool.fallbackNote == "Answers use gemma4:12b while qwen3.8:27b is away.")
    #expect(quiet.lastAnswerLine(thisComputer: "This Mac") == nil && quiet.fallbackNote == nil)
}

@Test func poolLinesNameThisMacAndStayOutWhenAlone() {
    let me = PoolState.Computer(id: "c_me", name: "Studio Mac")
    let other = PoolState.Member(id: "c_1", name: "Laptop")
    let local = PoolState(selfComputer: me, members: [other], join: .init(),
                          lastAnswer: .init(by: "This computer"), fallback: .init(asked: "big:70b", using: "mid:12b"))
    #expect(local.lastAnswerLine(thisComputer: "This Mac") == "Last answer: This Mac")
    #expect(local.fallbackNote == "Answers use mid:12b while big:70b is away.")
    let together = PoolState(selfComputer: me, members: [other], join: .init(),
                             fallback: .init(asked: "big:70b", using: "mid:12b", why: "combine"))
    #expect(together.fallbackNote == "big:70b needs more of your computers right now, so answers use mid:12b.")
    let decoded = try? gatewayDecoder().decode(PoolState.Fallback.self, from: Data(#"{"asked":"a","using":"b","why":"combine"}"#.utf8))
    #expect(decoded?.why == "combine")
    let alone = PoolState(selfComputer: me, members: [], join: .init(),
                          lastAnswer: .init(by: "This computer"), fallback: .init(asked: "big:70b", using: "mid:12b"))
    #expect(alone.lastAnswerLine(thisComputer: "This Mac") == nil && alone.fallbackNote == nil)
}

@Test func readsPoolStatusWithPartsMissing() throws {
    let pool = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},
     "members":[{"id":"a","name":"A","status":{"away":false,"busy":0,"models":null}},
                {"id":"b","name":"B","status":{}}],
     "join":{"open":false},
     "last_answer":{},"fallback":{"asked":"qwen3.8:27b"}}
    """.utf8))
    #expect(pool.members[0].status == PoolState.Status(away: false, busy: 0))
    #expect(pool.members[1].status == PoolState.Status(away: false, busy: 0))
    #expect(pool.lastAnswer == PoolState.Answer(by: ""))
    #expect(pool.fallback == PoolState.Fallback(asked: "qwen3.8:27b", using: ""))
}

@Test func readsFlatPoolErrors() {
    #expect(errorMessage(Data(#"{"code":"busy","message":"That computer is busy."}"#.utf8)) == "That computer is busy.")
}

@Test func poolFailureMeaning() {
    #expect(poolFailure(URLError(.timedOut)) as? GatewayError == .unreachable)
    #expect(poolFailure(URLError(.cannotConnectToHost)) as? GatewayError == .notRunning)
    #expect(poolFailure(URLError(.cancelled)) is CancellationError)
}

@Test func decodesPoolRules() throws {
    let json = """
    {"self":{"id":"c_me","name":"Studio Mac"},
     "members":[{"id":"c_1","name":"Laptop","addr":"x","added_at":"2026-12-03T10:00:00Z",
       "status":{"away":false,"busy":0,"models":[],"memory_gb":16,"gpu":false,"sharing":false,"why":"in_use","fetching":{"model":"gemma4:12b","percent":41.6}}},
      {"id":"c_2","name":"Old PC","addr":"y","added_at":"2026-12-03T10:00:00Z",
       "status":{"away":false,"busy":1,"models":[],"memory_gb":8,"gpu":false,"sharing":false,"why":"something_new","fetching":null}}],
     "join":{"open":false,"code":"","from_name":"","joined":false,"confirmed":false,"until":null},
     "rules":{"share":true,"only_idle":true,"not_on_battery":false,"max_memory_pct":50,"paused_until":"2026-12-05T10:30:00Z"},
     "sharing_now":{"ok":false,"why":"paused"},"laptop":true,"idle_known":false}
    """
    let pool = try gatewayDecoder().decode(PoolState.self, from: Data(json.utf8))
    #expect(pool.rules.share && pool.rules.onlyIdle && !pool.rules.notOnBattery && pool.rules.maxMemoryPct == 50)
    #expect(pool.rules.pausedUntil != nil)
    #expect(pool.sharingNow == PoolState.SharingNow(ok: false, why: "paused"))
    #expect(pool.paused && pool.laptop && !pool.idleKnown)
    #expect(pool.sharingLine(timeStyle: { _ in "10:30" }) == "Paused until 10:30")
    // A known reason and the download show; a computer not sharing for a
    // reason we don't know is never called Ready.
    #expect(pool.members[0].status?.stateText == "In use · Downloading · 42%")
    #expect(pool.members[1].status?.stateText == "Not sharing right now")
    #expect(PoolState.Status(away: false, busy: 1, sharing: true).stateText == "Ready · Answering")
    #expect(PoolState.Status(away: false, busy: 0).stateText == "Ready")
    #expect(PoolState.Status(away: false, busy: 0, why: "rules_not_read", sharing: false).stateText == "Starting")

    // Older gateways send none of this: sharing, defaults.
    let old = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},"members":[],
     "join":{"open":false,"code":"","from_name":"","joined":false,"confirmed":false,"until":null}}
    """.utf8))
    #expect(old.sharingLine() == "Sharing now" && !old.paused && old.rules.maxMemoryPct == 75)
}

@Test func sharingLines() {
    func line(_ why: String, ok: Bool = false) -> String? {
        PoolState(selfComputer: .init(id: "a", name: "A"), members: [], join: .init(),
                  sharingNow: .init(ok: ok, why: why)).sharingLine()
    }
    #expect(line("", ok: true) == "Sharing now")
    #expect(line("in_use") == "Waiting until you're away")
    #expect(line("on_battery") == "Waiting for power")
    #expect(line("off") == "Sharing is off")
    #expect(line("paused") == "Paused")
    #expect(line("rules_not_read") == "Starting")
    #expect(line("something_new") == "Not sharing right now")
}

@Test func readsPhonesAndPhonePairing() throws {
    let pool = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},"members":[],
     "join":{"open":false},
     "phones":[{"id":"p1","name":"Sam's iPhone","added_by":"Studio Mac","added_at":"2026-12-05T10:00:00.5Z"}],
     "phone_pairing":{"open":true,"url":"traceengine://pair?v=1&f=ab&s=cd&a=192.168.1.4%3A47632",
       "until":"2026-12-05T10:05:00Z","phone_name":"Sam's iPhone","code":"K7M-2QX","allowed":false,"phone_id":""}}
    """.utf8))
    #expect(pool.phones == [PoolState.Phone(id: "p1", name: "Sam's iPhone", addedBy: "Studio Mac",
                                             addedAt: pool.phones[0].addedAt)])
    #expect(pool.phonePairing.open && pool.phonePairing.code == "K7M-2QX" && !pool.phonePairing.allowed)
    #expect(pool.phonePairing.phoneName == "Sam's iPhone" && pool.phonePairing.until != nil)
    #expect(pool.phonePairing.hasAddress)

    // An older gateway, or a closed window, sends parts missing or null.
    let none = try gatewayDecoder().decode(PoolState.self, from: Data("""
    {"self":{"id":"c_me","name":"Studio Mac"},"members":[],"join":{"open":false},
     "phone_pairing":{"open":false,"url":"","until":null,"phone_name":"","code":"","allowed":false,"phone_id":"p1"}}
    """.utf8))
    #expect(none.phones.isEmpty && !none.phonePairing.open && none.phonePairing.until == nil)
    #expect(none.phonePairing.phoneID == "p1" && !none.phonePairing.hasAddress)
    let bare = try gatewayDecoder().decode(PoolState.self, from: Data(#"{"self":{"id":"c","name":"M"},"members":[],"join":{}}"#.utf8))
    #expect(bare.phones.isEmpty && bare.phonePairing == PoolState.PhonePairing())
}

@Test func phoneQRIsSquareWithWholePixels() throws {
    let link = "traceengine://pair?v=1&n=Studio&f=ab12&s=cd34&a=192.168.1.20%3A47632"
    let image = try #require(PhoneQR.image(for: link))
    #expect(image.width == image.height && image.width >= 100)
    #expect(PhoneQR.image(for: "") == nil)
    #expect(PhoneQR.image(for: link)?.width == image.width)
}

@Test func decodesWhereModelsRun() throws {
    let json = """
    [{"name":"a","where":"here","member":"","words_per_second":9,"beta":false},
     {"name":"b","where":"member","member":"Mac Studio","words_per_second":6,"beta":false},
     {"name":"c","where":"together","member":"","words_per_second":4,"beta":true},
     {"name":"d","where":"none","member":"","words_per_second":0,"beta":false},
     {"name":"e","where":"something new","member":"","words_per_second":3,"beta":false}]
    """
    let list = try gatewayDecoder().decode([ModelWhere].self, from: Data(json.utf8))
    #expect(list.map(\.name) == ["a", "b", "c", "d", "e"])
    #expect(list.map(\.where) == [.here, .member, .together, .nowhere, .nowhere])
    #expect(list[2].beta)
    #expect(list[0].runsText == "Runs on this Mac")
    #expect(list[1].runsText == "Runs on Mac Studio")
    #expect(list[2].runsText == "Runs on your computers together")
    #expect(list[3].runsText == nil)
    #expect(list[0].speedText == "about 9 words a second")
    #expect(list[3].speedText == nil)
}

@Test func speedTextIsSingularForOneWord() {
    #expect(ModelWhere(name: "a", where: .here, wordsPerSecond: 1).speedText == "about 1 word a second")
}

@Test func biggerModelsDecode() throws {
    let json = """
    {"supported":true,"ready":true,"setup_mb":269,"percent":0,"download_percent":12.5,"downloading":"bigger/b","in_use":"bigger/a",
     "models":[{"name":"bigger/a","title":"A 95B","size_bytes":33100000000,"tokens_per_second":7.3,"words_per_second":5,"license":"other","license_url":"https://example.com/l","installed":true,"id":""},
               {"name":"bigger/b","title":"B","size_bytes":36800000000,"tokens_per_second":1,"words_per_second":1,"license":"apache-2.0","installed":false,"id":""}]}
    """
    let b = try JSONDecoder().decode(BiggerModels.self, from: Data(json.utf8))
    #expect(b.supported && b.ready && b.busy && b.stage == nil && b.setupMB == 269 && b.inUse == "bigger/a")
    #expect(b.models[0].speedText == "about 5 words a second" && b.models[0].sizeText == "33 GB")
    #expect(b.models[0].licensePage != nil && b.models[1].licensePage == nil)
    #expect(b.models[1].speedText == "about 1 word a second")
}

import Foundation

setvbuf(stdout, nil, _IOLBF, 0)
let args = CommandLine.arguments
if let i = args.firstIndex(of: "--self-test"), args.count > i + 2 {
    await selfTest(app: args[i + 1], save: args[i + 2])
} else if args.contains("--stand-in") {
    await standIn()
} else {
    TrialApp.main()
}

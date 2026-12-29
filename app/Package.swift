// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "TraceEngineApp",
    platforms: [.macOS(.v26)],
    products: [
        .executable(name: "TraceEngine", targets: ["TraceEngine"]),
        .executable(name: "TraceEngineWindowApp", targets: ["TraceEngineWindowApp"]),
        // The app as a library, for an edition built on it (see Edition).
        .library(name: "TraceEngineShell", targets: ["TraceEngineShell"]),
        .library(name: "TraceEngineCore", targets: ["TraceEngineCore"]),
    ],
    dependencies: [
        // Signed automatic updates, as most Mac apps outside the App Store use.
        .package(url: "https://github.com/sparkle-project/Sparkle", from: "2.6.0"),
    ],
    targets: [
        // Talking to the gateway: no UI, so it can be tested.
        .target(name: "TraceEngineCore"),
        // The look and the views, fed plain values so they can be rendered
        // without a running gateway.
        .target(name: "TraceEngineUI", dependencies: ["TraceEngineCore"],
                resources: [.copy("Fonts"), .copy("Images")]),
        // The menu-bar app, as a library: its executable is one line, and
        // an edition can build its own on it.
        .target(name: "TraceEngineShell", dependencies: [
            "TraceEngineCore", "TraceEngineUI", "TraceEngineWindows", .product(name: "Sparkle", package: "Sparkle"),
        ]),
        .executableTarget(name: "TraceEngine", dependencies: ["TraceEngineShell"]),
        // Showing an app that runs on another computer: the picture one way, the
        // pointer and keys the other.
        .target(name: "TraceEngineWindows", swiftSettings: [.swiftLanguageMode(.v5)]),
        // An app on another computer as an app of its own here.
        .executableTarget(name: "TraceEngineWindowApp", dependencies: ["TraceEngineCore", "TraceEngineWindows"], swiftSettings: [.swiftLanguageMode(.v5)]),
        // A trial of it between two Macs, before it goes into the app.
        .executableTarget(name: "WindowTrial", dependencies: ["TraceEngineWindows"], swiftSettings: [.swiftLanguageMode(.v5)]),
        // Renders the windows to PNG files with sample data, for review.
        .executableTarget(name: "TraceEnginePreviews", dependencies: ["TraceEngineCore", "TraceEngineUI", "TraceEngineShell", "TraceEngineWindows"]),
        .testTarget(name: "TraceEngineCoreTests", dependencies: ["TraceEngineCore"]),
    ]
)

// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "TraceEngineApp",
    platforms: [.macOS(.v26)],
    products: [
        .executable(name: "TraceEngine", targets: ["TraceEngine"]),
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
            "TraceEngineCore", "TraceEngineUI", .product(name: "Sparkle", package: "Sparkle"),
        ]),
        .executableTarget(name: "TraceEngine", dependencies: ["TraceEngineShell"]),
        // Renders the windows to PNG files with sample data, for review.
        .executableTarget(name: "TraceEnginePreviews", dependencies: ["TraceEngineCore", "TraceEngineUI", "TraceEngineShell"]),
        .testTarget(name: "TraceEngineCoreTests", dependencies: ["TraceEngineCore"]),
    ]
)

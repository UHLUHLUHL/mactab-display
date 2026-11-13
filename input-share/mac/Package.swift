// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "MacTabInputShare",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "InputShareCore", targets: ["InputShareCore"]),
        .executable(name: "MacTabInputShare", targets: ["MacTabInputShare"])
    ],
    targets: [
        .target(name: "InputShareCore"),
        .executableTarget(name: "MacTabInputShare", dependencies: ["InputShareCore"]),
        .executableTarget(name: "InputShareCoreChecks", dependencies: ["InputShareCore"], path: "Tests/InputShareCoreTests")
    ]
)

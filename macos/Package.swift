// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "RotaBar",
    platforms: [.macOS(.v14)],
    targets: [
        .executableTarget(name: "RotaBar", path: "Sources/RotaBar")
    ]
)

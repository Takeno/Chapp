// swift-tools-version: 5.10

import PackageDescription

let package = Package(
    name: "ChappDesktop",
    platforms: [.macOS(.v14)],
    products: [.executable(name: "ChappDesktop", targets: ["ChappDesktop"])],
    dependencies: [
        .package(url: "https://github.com/airbnb/lottie-spm.git", exact: "4.6.1"),
    ],
    targets: [
        .systemLibrary(name: "CZlib"),
        .executableTarget(name: "ChappDesktop", dependencies: [
            "CZlib", .product(name: "Lottie", package: "lottie-spm"),
        ]),
        .testTarget(name: "ChappDesktopTests", dependencies: ["ChappDesktop"]),
    ]
)

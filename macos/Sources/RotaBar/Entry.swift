import AppKit
import SwiftUI

/// Starts the menu bar app, or with `--snapshot FILE [light|dark]` renders the
/// popover once to a PNG (for docs and checks) and exits.
@main
enum Entry {
    static func main() {
        let args = CommandLine.arguments
        if let i = args.firstIndex(of: "--snapshot"), i + 1 < args.count {
            let out = URL(fileURLWithPath: args[i + 1])
            let dark = args.count > i + 2 && args[i + 2] == "dark"
            // Show the matching choice selected in the theme switch.
            UserDefaults.standard.set(dark ? "dark" : "light", forKey: "theme")
            Task { @MainActor in
                let store = Store()
                await store.refresh()
                let view = PopoverView()
                    .environmentObject(store)
                    .environment(\.colorScheme, dark ? .dark : .light)
                    .background(dark ? Color(hex: "2A2F38") : Color(hex: "FBFBFC"))
                let r = ImageRenderer(content: view)
                r.scale = 2
                if let img = r.nsImage, let tiff = img.tiffRepresentation,
                   let png = NSBitmapImageRep(data: tiff)?.representation(using: .png, properties: [:]) {
                    try? png.write(to: out)
                }
                exit(0)
            }
            NSApplication.shared.run()
            return
        }
        RotaBarApp.main()
    }
}

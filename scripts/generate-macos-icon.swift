import AppKit
import Foundation

struct Palette {
    let top: NSColor
    let bottom: NSColor
    let badge: NSColor
}

let iconNames: [(String, Int)] = [
    ("icon_16x16.png", 16),
    ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32),
    ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128),
    ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256),
    ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512),
    ("icon_512x512@2x.png", 1024),
]

func usage() -> Never {
    fputs("usage: generate-macos-icon.swift <agent|access> <output-iconset-dir>\n", stderr)
    exit(1)
}

guard CommandLine.arguments.count == 3 else {
    usage()
}

let kind = CommandLine.arguments[1]
let outputDir = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)

let palette: Palette
let badgeText: String
switch kind {
case "agent":
    palette = Palette(
        top: NSColor(calibratedRed: 0.11, green: 0.45, blue: 0.96, alpha: 1),
        bottom: NSColor(calibratedRed: 0.05, green: 0.78, blue: 0.72, alpha: 1),
        badge: NSColor(calibratedRed: 0.91, green: 0.98, blue: 1.00, alpha: 1)
    )
    badgeText = "AG"
case "access":
    palette = Palette(
        top: NSColor(calibratedRed: 0.44, green: 0.29, blue: 0.96, alpha: 1),
        bottom: NSColor(calibratedRed: 0.96, green: 0.40, blue: 0.22, alpha: 1),
        badge: NSColor(calibratedRed: 1.00, green: 0.95, blue: 0.90, alpha: 1)
    )
    badgeText = "AC"
default:
    usage()
}

try FileManager.default.createDirectory(at: outputDir, withIntermediateDirectories: true)

func paragraph(style: NSTextAlignment) -> NSParagraphStyle {
    let p = NSMutableParagraphStyle()
    p.alignment = style
    return p
}

func drawIcon(size: Int, fileURL: URL) throws {
    guard let bitmap = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: size,
        pixelsHigh: size,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else {
        throw NSError(domain: "icon", code: 1, userInfo: [NSLocalizedDescriptionKey: "failed to allocate bitmap"])
    }

    bitmap.size = NSSize(width: size, height: size)
    NSGraphicsContext.saveGraphicsState()
    defer { NSGraphicsContext.restoreGraphicsState() }

    guard let graphicsContext = NSGraphicsContext(bitmapImageRep: bitmap) else {
        throw NSError(domain: "icon", code: 2, userInfo: [NSLocalizedDescriptionKey: "missing bitmap graphics context"])
    }
    NSGraphicsContext.current = graphicsContext
    graphicsContext.cgContext.interpolationQuality = .high

    let rect = NSRect(x: 0, y: 0, width: size, height: size)
    let background = NSBezierPath(roundedRect: rect, xRadius: CGFloat(size) * 0.22, yRadius: CGFloat(size) * 0.22)
    let gradient = NSGradient(starting: palette.top, ending: palette.bottom)
    gradient?.draw(in: background, angle: -90)

    let innerInset = CGFloat(size) * 0.10
    let innerRect = rect.insetBy(dx: innerInset, dy: innerInset * 1.05)
    let inner = NSBezierPath(roundedRect: innerRect, xRadius: CGFloat(size) * 0.16, yRadius: CGFloat(size) * 0.16)
    NSColor(calibratedWhite: 1.0, alpha: 0.14).setFill()
    inner.fill()

    let titleFont = NSFont.systemFont(ofSize: CGFloat(size) * 0.24, weight: .bold)
    let titleAttrs: [NSAttributedString.Key: Any] = [
        .font: titleFont,
        .foregroundColor: NSColor.white,
        .paragraphStyle: paragraph(style: .center)
    ]
    let title = NSAttributedString(string: "4Port", attributes: titleAttrs)
    let titleRect = NSRect(
        x: innerRect.minX,
        y: innerRect.midY + CGFloat(size) * 0.03,
        width: innerRect.width,
        height: CGFloat(size) * 0.22
    )
    title.draw(in: titleRect)

    let badgeWidth = CGFloat(size) * 0.36
    let badgeHeight = CGFloat(size) * 0.18
    let badgeRect = NSRect(
        x: rect.midX - badgeWidth/2,
        y: rect.minY + CGFloat(size) * 0.17,
        width: badgeWidth,
        height: badgeHeight
    )
    let badge = NSBezierPath(roundedRect: badgeRect, xRadius: badgeHeight / 2, yRadius: badgeHeight / 2)
    palette.badge.setFill()
    badge.fill()

    let badgeFont = NSFont.monospacedSystemFont(ofSize: CGFloat(size) * 0.10, weight: .bold)
    let badgeAttrs: [NSAttributedString.Key: Any] = [
        .font: badgeFont,
        .foregroundColor: NSColor(calibratedWhite: 0.10, alpha: 1),
        .paragraphStyle: paragraph(style: .center)
    ]
    let badgeString = NSAttributedString(string: badgeText, attributes: badgeAttrs)
    let badgeTextRect = NSRect(
        x: badgeRect.minX,
        y: badgeRect.minY + CGFloat(size) * 0.025,
        width: badgeRect.width,
        height: badgeRect.height
    )
    badgeString.draw(in: badgeTextRect)

    guard let png = bitmap.representation(using: .png, properties: [:]) else {
        throw NSError(domain: "icon", code: 3, userInfo: [NSLocalizedDescriptionKey: "failed to encode png"])
    }
    try png.write(to: fileURL)
}

for (name, size) in iconNames {
    try drawIcon(size: size, fileURL: outputDir.appendingPathComponent(name))
}

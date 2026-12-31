// Decodes the QR golden files with CoreImage, a decoder independent of Go
// (macOS; not run by make or go test):
//   swift internal/qr/testdata/check-qr.swift internal/qr/testdata
// Each *.txt file holds the input in hex on the first line, then the matrix
// as lines of '#' (dark) and '.' (light). The script renders the matrix with
// a 4-module quiet zone at 8 px per module and checks the decoded message.
import CoreImage
import Foundation

func hx(_ s: String) -> Data {
    var d = Data()
    var i = s.startIndex
    while i < s.endIndex { let j = s.index(i, offsetBy: 2); d.append(UInt8(s[i..<j], radix: 16)!); i = j }
    return d
}
func check(_ name: String, _ ok: Bool, _ note: String) {
    print((ok ? "ok   " : "FAIL ") + name + " " + note); if !ok { exit(1) }
}

func render(_ rows: [[Bool]]) -> CGImage {
    let scale = 8, quiet = 4
    let side = (rows.count + 2 * quiet) * scale
    var pixels = [UInt8](repeating: 255, count: side * side)
    for (r, row) in rows.enumerated() {
        for (c, dark) in row.enumerated() where dark {
            for y in 0..<scale {
                for x in 0..<scale {
                    pixels[((r + quiet) * scale + y) * side + (c + quiet) * scale + x] = 0
                }
            }
        }
    }
    let provider = CGDataProvider(data: Data(pixels) as CFData)!
    return CGImage(width: side, height: side, bitsPerComponent: 8, bitsPerPixel: 8, bytesPerRow: side,
                   space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGBitmapInfo(rawValue: 0),
                   provider: provider, decode: nil, shouldInterpolate: false, intent: .defaultIntent)!
}

let dir = URL(fileURLWithPath: CommandLine.arguments[1])
let detector = CIDetector(ofType: CIDetectorTypeQRCode, context: nil,
                          options: [CIDetectorAccuracy: CIDetectorAccuracyHigh])!
let files = try! FileManager.default.contentsOfDirectory(atPath: dir.path).filter { $0.hasSuffix(".txt") }.sorted()
check("golden files found", !files.isEmpty, "(\(files.count))")
for name in files {
    let lines = try! String(contentsOf: dir.appendingPathComponent(name), encoding: .utf8)
        .split(separator: "\n").map(String.init)
    let input = hx(lines[0])
    let rows = lines.dropFirst().map { $0.map { $0 == "#" } }
    let features = detector.features(in: CIImage(cgImage: render(rows))).compactMap { $0 as? CIQRCodeFeature }
    let message = features.first?.messageString
    let version = features.first?.symbolDescriptor?.symbolVersion ?? 0
    let level = features.first?.symbolDescriptor.map { String(UnicodeScalar(UInt8($0.errorCorrectionLevel.rawValue))) } ?? "?"
    check(name, message.map { Data($0.utf8) } == input,
          "(\(input.count) bytes, size \(rows.count), version \(version), level \(level))")
}

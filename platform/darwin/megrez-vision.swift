// megrez-vision — macOS system OCR helper for megrez.
//
// usage: megrez-vision <file.pdf> <pages:1,3,5> <scale> <langs:zh-Hans,en-US>
// output: {"pages":[{"page":1,"lines":[{"text":..,"x":..,"y":..,"w":..,"h":..,"conf":..}]}]}
//
// Coordinates are PDF points with the origin at the bottom-left of the page,
// which is the same space the extractor uses for the text layer.
import Foundation
import Vision
import PDFKit
import AppKit

struct Line: Codable {
    let text: String
    let x: Double
    let y: Double
    let w: Double
    let h: Double
    let conf: Double
}

struct PageOut: Codable {
    let page: Int
    let lines: [Line]
}

struct DocOut: Codable {
    let pages: [PageOut]
    var error: String?
}

func emit(_ doc: DocOut) -> Never {
    let enc = JSONEncoder()
    enc.outputFormatting = [.withoutEscapingSlashes]
    if let data = try? enc.encode(doc), let s = String(data: data, encoding: .utf8) {
        print(s)
    } else {
        print("{\"pages\":[],\"error\":\"encode failed\"}")
    }
    exit(0)
}

let args = CommandLine.arguments

// render mode: megrez-vision --render <pdf> <page> <scale> <out.png>
if args.count >= 6, args[1] == "--render" {
    let pdfPath = args[2]
    let pageNo = Int(args[3]) ?? 1
    let scale = Double(args[4]) ?? 3.0
    let outPath = args[5]
    guard let pdf = PDFDocument(url: URL(fileURLWithPath: pdfPath)),
          pageNo >= 1, pageNo <= pdf.pageCount,
          let page = pdf.page(at: pageNo - 1) else {
        print("{\"pages\":[],\"error\":\"render: cannot open page\"}")
        exit(2)
    }
    let bounds = page.bounds(for: .mediaBox)
    let target = CGSize(width: max(bounds.width * scale, 600), height: max(bounds.height * scale, 600))
    let thumb = page.thumbnail(of: target, for: .mediaBox)
    guard let tiff = thumb.tiffRepresentation,
          let rep = NSBitmapImageRep(data: tiff),
          let png = rep.representation(using: .png, properties: [:]) else {
        print("{\"pages\":[],\"error\":\"render failed\"}")
        exit(3)
    }
    do {
        try png.write(to: URL(fileURLWithPath: outPath))
    } catch {
        print("{\"pages\":[],\"error\":\"write failed\"}")
        exit(4)
    }
    print("{\"pages\":[],\"error\":\"\",\"rendered\":\(pageNo),\"width\":\(bounds.width),\"height\":\(bounds.height)}")
    exit(0)
}

guard args.count >= 3 else {
    print("{\"pages\":[],\"error\":\"usage: megrez-vision <pdf> <pages> <scale> <langs>\"}")
    exit(2)
}

let pdfPath = args[1]
let pageList = args[2].split(separator: ",").compactMap { Int($0) }
let scale = args.count > 3 ? (Double(args[3]) ?? 3.0) : 3.0
let langs = args.count > 4 ? args[4].split(separator: ",").map(String.init) : ["zh-Hans", "zh-Hant", "en-US"]

guard let pdf = PDFDocument(url: URL(fileURLWithPath: pdfPath)) else {
    emit(DocOut(pages: [], error: "cannot open pdf"))
}

var out: [PageOut] = []
for pageNo in pageList {
    guard pageNo >= 1, pageNo <= pdf.pageCount, let page = pdf.page(at: pageNo - 1) else { continue }
    let bounds = page.bounds(for: .mediaBox)
    let target = CGSize(width: max(bounds.width * scale, 600), height: max(bounds.height * scale, 600))
    let thumb = page.thumbnail(of: target, for: .mediaBox)
    guard let cg = thumb.cgImage(forProposedRect: nil, context: nil, hints: nil) else {
        out.append(PageOut(page: pageNo, lines: []))
        continue
    }

    let req = VNRecognizeTextRequest()
    req.recognitionLevel = .accurate
    req.usesLanguageCorrection = true
    req.recognitionLanguages = langs
    req.revision = VNRecognizeTextRequestRevision3

    let handler = VNImageRequestHandler(cgImage: cg, options: [:])
    var lines: [Line] = []
    do {
        try handler.perform([req])
        for obs in (req.results ?? []) {
            guard let top = obs.topCandidates(1).first else { continue }
            let bb = obs.boundingBox // normalized, origin bottom-left
            let w = bounds.width
            let h = bounds.height
            lines.append(Line(
                text: top.string,
                x: Double(bb.minX) * Double(w),
                y: Double(bb.minY) * Double(h),
                w: Double(bb.width) * Double(w),
                h: Double(bb.height) * Double(h),
                conf: Double(top.confidence)))
        }
    } catch {
        out.append(PageOut(page: pageNo, lines: []))
        continue
    }
    out.append(PageOut(page: pageNo, lines: lines))
}

emit(DocOut(pages: out, error: nil))

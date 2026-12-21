import AppKit

// Compile the project's three vector cards into the macOS icon canvas, without a tile.
let svg = try String(contentsOfFile: "internal/web/static/icons/icon.svg", encoding: .utf8)
let bitmap = NSBitmapImageRep(bitmapDataPlanes:nil, pixelsWide:1024, pixelsHigh:1024,
    bitsPerSample:8, samplesPerPixel:4, hasAlpha:true, isPlanar:false,
    colorSpaceName:.deviceRGB, bytesPerRow:0, bitsPerPixel:0)!
let context = NSGraphicsContext(bitmapImageRep:bitmap)!.cgContext
context.clear(CGRect(x:0,y:0,width:1024,height:1024))
context.translateBy(x:512,y:512)
context.scaleBy(x:3.0,y:-3.0)
context.translateBy(x:-256,y:-248)
let doc = try XMLDocument(xmlString:svg)
let cards = try doc.nodes(forXPath:"//*[local-name()='rect']")
precondition(cards.count == 3)
let layers = cards.map { node -> (CGPath, CGColor) in
    let rect = node as! XMLElement
    func attr(_ name:String)->String { rect.attribute(forName:name)!.stringValue! }
    func value(_ name:String)->CGFloat { CGFloat(Double(attr(name))!) }
    let hex = svg.components(separatedBy:".\(attr("class")) { fill: #")[1].prefix(6)
    let rgb = Int(hex,radix:16)!
    let color = CGColor(srgbRed:CGFloat(rgb >> 16)/255,green:CGFloat((rgb >> 8)&255)/255,blue:CGFloat(rgb&255)/255,alpha:1)
    let path = CGPath(roundedRect:CGRect(x:value("x"),y:value("y"),width:value("width"),height:value("height")),cornerWidth:value("rx"),cornerHeight:value("rx"),transform:nil)
    return (path, color)
}

// Paint all outlines first so only the outside of the stack has a white rim.
context.setStrokeColor(CGColor(gray: 1, alpha: 1))
context.setLineWidth(16)
for (path, _) in layers {
    context.addPath(path)
    context.strokePath()
}
for (path, color) in layers {
    context.setFillColor(color)
    context.addPath(path)
    context.fillPath()
}
precondition(bitmap.colorAt(x:0,y:0)!.alphaComponent == 0)
try bitmap.representation(using:.png,properties:[:])!.write(to:URL(fileURLWithPath:"src-tauri/icons/icon.png"))

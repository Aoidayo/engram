import AppKit

// Compile the project's three vector cards onto a white rounded-square macOS icon tile.
let svg = try String(contentsOfFile: "internal/web/static/icons/icon.svg", encoding: .utf8)
let bitmap = NSBitmapImageRep(bitmapDataPlanes:nil, pixelsWide:1024, pixelsHigh:1024,
    bitsPerSample:8, samplesPerPixel:4, hasAlpha:true, isPlanar:false,
    colorSpaceName:.deviceRGB, bytesPerRow:0, bitsPerPixel:0)!
let context = NSGraphicsContext(bitmapImageRep:bitmap)!.cgContext
context.clear(CGRect(x:0,y:0,width:1024,height:1024))

// Match the standard macOS icon grid: an 824 px tile inset 100 px from every edge.
let tile = CGPath(roundedRect:CGRect(x:100,y:100,width:824,height:824),
    cornerWidth:185,cornerHeight:185,transform:nil)
context.setFillColor(CGColor(gray:1,alpha:1))
context.addPath(tile)
context.fillPath()

// Keep the cards at about two thirds of the tile width so they read at Dock size.
context.translateBy(x:512,y:512)
context.scaleBy(x:2.25,y:-2.25)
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

for (path, color) in layers {
    context.setFillColor(color)
    context.addPath(path)
    context.fillPath()
}
precondition(bitmap.colorAt(x:0,y:0)!.alphaComponent == 0)
let tileSample = bitmap.colorAt(x:512,y:150)!
precondition(tileSample.alphaComponent == 1 && tileSample.redComponent == 1
    && tileSample.greenComponent == 1 && tileSample.blueComponent == 1)
try bitmap.representation(using:.png,properties:[:])!.write(to:URL(fileURLWithPath:"src-tauri/icons/icon.png"))

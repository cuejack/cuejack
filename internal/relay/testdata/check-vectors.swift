// Checks the relay vectors with CryptoKit, an implementation independent of Go
// (macOS; not run by make; the CuejackKit step turns it into a package test):
//   swift internal/relay/testdata/check-vectors.swift internal/relay/testdata
// It reads noise-ik-vectors.json (published Noise_IK_25519_AESGCM_SHA256
// vectors) and vectors.json (Cuejack's), with its own Noise IK below.
import CryptoKit
import Foundation

func hx(_ s: String) -> Data {
    var d = Data()
    var i = s.startIndex
    while i < s.endIndex { let j = s.index(i, offsetBy: 2); d.append(UInt8(s[i..<j], radix: 16)!); i = j }
    return d
}
func hex(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }
func check(_ name: String, _ ok: Bool) { print((ok ? "ok   " : "FAIL ") + name); if !ok { exit(1) } }
func load(_ path: String) -> [String: Any] {
    try! JSONSerialization.jsonObject(with: Data(contentsOf: URL(fileURLWithPath: path))) as! [String: Any]
}

// Noise (revision 34), Noise_IK_25519_AESGCM_SHA256 only.
func hmac(_ key: Data, _ data: Data) -> Data {
    Data(HMAC<SHA256>.authenticationCode(for: data, using: SymmetricKey(data: key)))
}
func hkdf2(_ ck: Data, _ ikm: Data) -> (Data, Data) {
    let temp = hmac(ck, ikm)
    let o1 = hmac(temp, Data([1]))
    return (o1, hmac(temp, o1 + Data([2])))
}
final class CipherState {
    var k: SymmetricKey?
    var n: UInt64 = 0
    func nonce() -> AES.GCM.Nonce {
        var be = n.bigEndian
        return try! AES.GCM.Nonce(data: Data(count: 4) + Data(bytes: &be, count: 8))
    }
    func encrypt(_ ad: Data, _ pt: Data) -> Data {
        guard let k else { return pt }
        let box = try! AES.GCM.seal(pt, using: k, nonce: nonce(), authenticating: ad)
        n += 1
        return box.ciphertext + box.tag
    }
    func decrypt(_ ad: Data, _ ct: Data) -> Data? {
        guard let k else { return ct }
        guard let box = try? AES.GCM.SealedBox(nonce: nonce(), ciphertext: ct.dropLast(16), tag: ct.suffix(16)),
              let pt = try? AES.GCM.open(box, using: k, authenticating: ad) else { return nil }
        n += 1
        return pt
    }
}
final class Symmetric {
    var ck: Data, h: Data
    let cs = CipherState()
    init() {
        var name = Data("Noise_IK_25519_AESGCM_SHA256".utf8)
        name.append(Data(count: 32 - name.count))
        h = name; ck = name
    }
    func mixHash(_ d: Data) { h = Data(SHA256.hash(data: h + d)) }
    func mixKey(_ ikm: Data) { let (a, b) = hkdf2(ck, ikm); ck = a; cs.k = SymmetricKey(data: b); cs.n = 0 }
    func encryptAndHash(_ pt: Data) -> Data { let c = cs.encrypt(h, pt); mixHash(c); return c }
    func decryptAndHash(_ c: Data) -> Data? { guard let p = cs.decrypt(h, c) else { return nil }; mixHash(c); return p }
    func split() -> (CipherState, CipherState) {
        let (a, b) = hkdf2(ck, Data())
        let c1 = CipherState(), c2 = CipherState()
        c1.k = SymmetricKey(data: a); c2.k = SymmetricKey(data: b)
        return (c1, c2)
    }
}
typealias Priv = Curve25519.KeyAgreement.PrivateKey
func priv(_ s: String) -> Priv { try! Priv(rawRepresentation: hx(s)) }
func dh(_ k: Priv, _ pub: Data) -> Data {
    try! k.sharedSecretFromKeyAgreement(with: .init(rawRepresentation: pub)).withUnsafeBytes { Data($0) }
}

// One IK handshake between an initiator and a responder; returns the
// messages, the payloads read, the hash and both pairs of states.
struct IKResult {
    var m1: Data, m2: Data, p1: Data, p2: Data, h: Data
    var iSend: CipherState, iRecv: CipherState, rSend: CipherState, rRecv: CipherState
}
func runIK(prologue: Data, iS: Priv, iE: Priv, rS: Priv, rE: Priv, payload1: Data, payload2: Data) -> IKResult {
    let i = Symmetric(), r = Symmetric()
    let rsPub = rS.publicKey.rawRepresentation
    for s in [i, r] { s.mixHash(prologue); s.mixHash(rsPub) }
    // -> e, es, s, ss
    var m1 = iE.publicKey.rawRepresentation
    i.mixHash(m1); i.mixKey(dh(iE, rsPub))
    m1 += i.encryptAndHash(iS.publicKey.rawRepresentation)
    i.mixKey(dh(iS, rsPub))
    m1 += i.encryptAndHash(payload1)
    let re = m1.prefix(32)
    r.mixHash(re); r.mixKey(dh(rS, re))
    let rs = r.decryptAndHash(m1.subdata(in: 32..<80))!
    r.mixKey(dh(rS, rs))
    let p1 = r.decryptAndHash(m1.suffix(from: 80))!
    // <- e, ee, se
    var m2 = rE.publicKey.rawRepresentation
    r.mixHash(m2); r.mixKey(dh(rE, re)); r.mixKey(dh(rE, rs))
    m2 += r.encryptAndHash(payload2)
    let (rc1, rc2) = r.split()
    let ie = m2.prefix(32)
    i.mixHash(ie); i.mixKey(dh(iE, ie)); i.mixKey(dh(iS, ie))
    let p2 = i.decryptAndHash(m2.suffix(from: 32))!
    let (ic1, ic2) = i.split()
    check("handshake hashes agree", i.h == r.h)
    return IKResult(m1: m1, m2: m2, p1: p1, p2: p2, h: i.h, iSend: ic1, iRecv: ic2, rSend: rc2, rRecv: rc1)
}

let dir = CommandLine.arguments[1]

// 1. Published vectors.
for v in load(dir + "/noise-ik-vectors.json")["vectors"] as! [[String: Any]] {
    let src = v["source"] as! String
    let msgs = v["messages"] as! [[String: String]]
    let r = runIK(prologue: hx(v["init_prologue"] as! String), iS: priv(v["init_static"] as! String),
                  iE: priv(v["init_ephemeral"] as! String), rS: priv(v["resp_static"] as! String),
                  rE: priv(v["resp_ephemeral"] as! String),
                  payload1: hx(msgs[0]["payload"]!), payload2: hx(msgs[1]["payload"]!))
    check(src + " message 1", hex(r.m1) == msgs[0]["ciphertext"]! && hex(r.p1) == msgs[0]["payload"]!)
    check(src + " message 2", hex(r.m2) == msgs[1]["ciphertext"]! && hex(r.p2) == msgs[1]["payload"]!)
    if let hh = v["handshake_hash"] as? String { check(src + " handshake hash", hex(r.h) == hh) }
    for (n, m) in msgs.dropFirst(2).enumerated() {
        let (send, recv) = n % 2 == 0 ? (r.iSend, r.rRecv) : (r.rSend, r.iRecv)
        let c = send.encrypt(Data(), hx(m["payload"]!))
        check("\(src) transport \(n)", hex(c) == m["ciphertext"]! && recv.decrypt(Data(), c).map(hex) == m["payload"]!)
    }
}

// 2. Cuejack's vectors: hellos are header (version, kind, channel) || Noise message.
let v = load(dir + "/vectors.json")
let inp = v["inputs"] as! [String: String], hs = v["handshake"] as! [String: String]
let chan = hx(inp["channelId"]!)
let pro = Data((v["protocolLabel"] as! String).utf8) + chan
check("prologue", hex(pro) == hs["prologue"]!)
let r = runIK(prologue: pro, iS: priv(inp["deviceStaticPrivate"]!), iE: priv(inp["clientEphemeralPrivate"]!),
              rS: priv(inp["macStaticPrivate"]!), rE: priv(inp["macEphemeralPrivate"]!),
              payload1: Data(), payload2: Data())
check("client hello", hex(Data([1, 1]) + chan + r.m1) == hs["clientHello"]!)
check("Mac hello", hex(Data([1, 2]) + chan + r.m2) == hs["macHello"]!)
check("handshake hash", hex(r.h) == hs["handshakeHash"]!)
check("c2m key", r.iSend.k!.withUnsafeBytes { hex(Data($0)) } == hs["c2mKey"]!)
check("m2c key", r.rSend.k!.withUnsafeBytes { hex(Data($0)) } == hs["m2cKey"]!)
// Frames: AAD = the first 27 bytes (header, seq, flags); seq = the state's n.
for m in v["messages"] as! [[String: Any]] {
    let dir = m["direction"] as! String
    let recv = dir == "c2m" ? r.rRecv : r.iRecv
    let frames = m["frames"] as! [[String: Any]]
    guard frames.allSatisfy({ $0["hex"] != nil }) else {
        recv.n += UInt64(frames.count)
        print("skip  long message (hash only): " + (m["comment"] as! String))
        continue
    }
    var plain = Data()
    for f in frames {
        let fr = hx(f["hex"] as! String)
        var be = recv.n.bigEndian
        check("frame seq is n", fr.subdata(in: 18..<26) == Data(bytes: &be, count: 8))
        plain += recv.decrypt(fr.prefix(27), fr.suffix(from: 27))!
    }
    check("message: " + (m["comment"] as! String), hex(plain) == m["plaintext"] as! String)
}

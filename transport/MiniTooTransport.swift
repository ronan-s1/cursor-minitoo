// Adapted from minitoo-control (https://github.com/ruvnet/minitoo-control)
// Original copyright (c) 2026 ruvnet, licensed under the MIT License.

import Foundation
import IOBluetooth

private let maxPacketFileBytes = 1_000_000
private let maxPackets = 1_024
private let maxPacketBytes = 1_024
private let requestFrame = Data([0x01, 0x07, 0x00, 0x04, 0x8b, 0x55, 0x00, 0x01, 0xec, 0x00, 0x02])
private let ackFrame = Data([0x01, 0x09, 0x00, 0x04, 0xbd, 0x55, 0x13, 0x01, 0x05, 0x00, 0x38, 0x01, 0x02])

private struct Response: Codable {
    let ready: Bool?
    let ok: Bool?
    let message: String?
    let packets: Int?
    let bytes: Int?
    let elapsedMs: Int?
    let sawRequest: Bool?
    let sawAck: Bool?
}

private func emit(_ response: Response) {
    let encoder = JSONEncoder()
    guard let data = try? encoder.encode(response), let line = String(data: data, encoding: .utf8) else { return }
    print(line)
    fflush(stdout)
}

private func log(_ message: String) {
    FileHandle.standardError.write(Data("\(message)\n".utf8))
}

private final class Delegate: NSObject, IOBluetoothRFCOMMChannelDelegate {
    private var received = Data()

    func reset() {
        received.removeAll(keepingCapacity: true)
    }

    func contains(_ needle: Data) -> Bool {
        received.range(of: needle) != nil
    }

    func rfcommChannelData(
        _ rfcommChannel: IOBluetoothRFCOMMChannel!,
        data dataPointer: UnsafeMutableRawPointer!,
        length dataLength: Int
    ) {
        guard dataLength > 0 else { return }
        received.append(Data(bytes: dataPointer, count: dataLength))
        if received.count > 65_536 {
            received.removeFirst(received.count - 65_536)
        }
    }

    func rfcommChannelOpenComplete(_ rfcommChannel: IOBluetoothRFCOMMChannel!, status error: IOReturn) {}
    func rfcommChannelClosed(_ rfcommChannel: IOBluetoothRFCOMMChannel!) {}
    func rfcommChannelWriteComplete(
        _ rfcommChannel: IOBluetoothRFCOMMChannel!,
        refcon: UnsafeMutableRawPointer!,
        status error: IOReturn,
        bytesWritten length: Int
    ) {}
    func rfcommChannelQueueSpaceAvailable(_ rfcommChannel: IOBluetoothRFCOMMChannel!) {}
}

private final class Transport {
    private let address: String
    private let channelID: BluetoothRFCOMMChannelID
    private let delegate = Delegate()
    private var device: IOBluetoothDevice?
    private var channel: IOBluetoothRFCOMMChannel?

    init(address: String, channelID: UInt8) {
        self.address = address
        self.channelID = BluetoothRFCOMMChannelID(channelID)
    }

    func open() throws {
        guard let device = IOBluetoothDevice(addressString: address) else {
            throw NSError(domain: "MiniTooTransport", code: 1, userInfo: [NSLocalizedDescriptionKey: "Bluetooth device not found"])
        }
        self.device = device
        var opened: IOBluetoothRFCOMMChannel?
        let result = device.openRFCOMMChannelSync(&opened, withChannelID: channelID, delegate: delegate)
        guard result == kIOReturnSuccess, let opened else {
            throw NSError(domain: "MiniTooTransport", code: Int(result), userInfo: [NSLocalizedDescriptionKey: "RFCOMM open failed status=\(result)"])
        }
        channel = opened
        RunLoop.current.run(until: Date().addingTimeInterval(0.25))
    }

    func close() {
        channel?.close()
        channel = nil
    }

    private func validateFrame(_ packet: Data) throws {
        guard packet.count >= 7, packet.first == 0x01, packet.last == 0x02 else {
            throw NSError(domain: "MiniTooTransport", code: 2, userInfo: [NSLocalizedDescriptionKey: "invalid packet frame"])
        }
        let declared = Int(packet[1]) | (Int(packet[2]) << 8)
        guard declared == packet.count - 4 else {
            throw NSError(domain: "MiniTooTransport", code: 3, userInfo: [NSLocalizedDescriptionKey: "packet length mismatch"])
        }
        var checksum = 0
        for byte in packet[1 ..< packet.count - 3] {
            checksum = (checksum + Int(byte)) & 0xffff
        }
        let expected = Int(packet[packet.count - 3]) | (Int(packet[packet.count - 2]) << 8)
        guard checksum == expected else {
            throw NSError(domain: "MiniTooTransport", code: 4, userInfo: [NSLocalizedDescriptionKey: "packet checksum mismatch"])
        }
    }

    private func parsePacketFile(_ path: String) throws -> [Data] {
        let url = URL(fileURLWithPath: path)
        guard url.isFileURL, url.path.hasPrefix("/") else {
            throw NSError(domain: "MiniTooTransport", code: 5, userInfo: [NSLocalizedDescriptionKey: "packet path must be absolute"])
        }
        let attributes = try FileManager.default.attributesOfItem(atPath: url.path)
        let size = (attributes[.size] as? NSNumber)?.intValue ?? 0
        guard size > 0, size <= maxPacketFileBytes else {
            throw NSError(domain: "MiniTooTransport", code: 6, userInfo: [NSLocalizedDescriptionKey: "packet file exceeds size limit"])
        }
        let bytes = try Data(contentsOf: url, options: [.mappedIfSafe])
        var packets: [Data] = []
        var offset = 0
        while offset + 2 <= bytes.count {
            let length = Int(bytes[offset]) | (Int(bytes[offset + 1]) << 8)
            offset += 2
            guard length >= 7, length <= maxPacketBytes, offset + length <= bytes.count else {
                throw NSError(domain: "MiniTooTransport", code: 7, userInfo: [NSLocalizedDescriptionKey: "invalid length-prefixed packet"])
            }
            let packet = Data(bytes[offset ..< offset + length])
            try validateFrame(packet)
            packets.append(packet)
            guard packets.count <= maxPackets else {
                throw NSError(domain: "MiniTooTransport", code: 8, userInfo: [NSLocalizedDescriptionKey: "too many packets"])
            }
            offset += length
        }
        guard offset == bytes.count, !packets.isEmpty else {
            throw NSError(domain: "MiniTooTransport", code: 9, userInfo: [NSLocalizedDescriptionKey: "trailing or empty packet data"])
        }
        return packets
    }

    private func waitFor(_ frame: Data, timeout: TimeInterval) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if delegate.contains(frame) { return true }
            RunLoop.current.run(until: Date().addingTimeInterval(0.01))
        }
        return delegate.contains(frame)
    }

    private func write(_ packet: Data) throws {
        guard let channel, channel.isOpen() else {
            throw NSError(domain: "MiniTooTransport", code: 10, userInfo: [NSLocalizedDescriptionKey: "RFCOMM channel is closed"])
        }
        var mutable = packet
        let length = UInt16(mutable.count)
        let result = mutable.withUnsafeMutableBytes { pointer in
            channel.writeSync(pointer.baseAddress, length: length)
        }
        guard result == kIOReturnSuccess else {
            throw NSError(domain: "MiniTooTransport", code: Int(result), userInfo: [NSLocalizedDescriptionKey: "RFCOMM write failed status=\(result)"])
        }
    }

    func send(path: String) throws -> Response {
        let started = ContinuousClock.now
        let packets = try parsePacketFile(path)
        delegate.reset()
        try write(packets[0])
        let sawRequest = waitFor(requestFrame, timeout: 1.2)
        guard sawRequest else {
            throw NSError(domain: "MiniTooTransport", code: 11, userInfo: [NSLocalizedDescriptionKey: "device did not request animation chunks"])
        }
        for packet in packets.dropFirst() {
            try write(packet)
            RunLoop.current.run(until: Date().addingTimeInterval(0.012))
        }
        let sawAck = waitFor(ackFrame, timeout: 4.0)
        let elapsed = started.duration(to: ContinuousClock.now)
        let elapsedMs = Int(elapsed.components.seconds * 1_000) + Int(elapsed.components.attoseconds / 1_000_000_000_000_000)
        guard sawAck else {
            return Response(ready: nil, ok: false, message: "final device acknowledgment not observed", packets: packets.count, bytes: packets.reduce(0) { $0 + $1.count }, elapsedMs: elapsedMs, sawRequest: true, sawAck: false)
        }
        return Response(ready: nil, ok: true, message: "display updated", packets: packets.count, bytes: packets.reduce(0) { $0 + $1.count }, elapsedMs: elapsedMs, sawRequest: true, sawAck: true)
    }
}

let arguments = CommandLine.arguments
guard arguments.count == 3 else {
    emit(Response(ready: false, ok: false, message: "usage: minitoo-transport <BT_ADDRESS> <RFCOMM_CHANNEL>", packets: nil, bytes: nil, elapsedMs: nil, sawRequest: nil, sawAck: nil))
    exit(64)
}
let address = arguments[1]
guard let channel = UInt8(arguments[2]), channel >= 1, channel <= 30 else {
    emit(Response(ready: false, ok: false, message: "RFCOMM channel must be 1..30", packets: nil, bytes: nil, elapsedMs: nil, sawRequest: nil, sawAck: nil))
    exit(64)
}

private let transport = Transport(address: address, channelID: channel)
do {
    try transport.open()
    emit(Response(ready: true, ok: nil, message: "RFCOMM open", packets: nil, bytes: nil, elapsedMs: nil, sawRequest: nil, sawAck: nil))
    while let line = readLine() {
        let path = line.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !path.isEmpty else { continue }
        do {
            emit(try transport.send(path: path))
        } catch {
            emit(Response(ready: nil, ok: false, message: error.localizedDescription, packets: nil, bytes: nil, elapsedMs: nil, sawRequest: nil, sawAck: nil))
        }
    }
    transport.close()
} catch {
    log(error.localizedDescription)
    emit(Response(ready: false, ok: false, message: error.localizedDescription, packets: nil, bytes: nil, elapsedMs: nil, sawRequest: nil, sawAck: nil))
    exit(1)
}

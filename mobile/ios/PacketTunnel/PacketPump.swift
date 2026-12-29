import Foundation

// One read outstanding on packetFlow. There is no unbounded intermediate
// packet queue. The opposite direction blocks only on its dedicated reader.
final class PacketPump {
    static let mtu = 1400
    typealias Read = (@escaping @Sendable ([Data], [NSNumber]) -> Void) -> Void
    typealias Write = ([Data], [NSNumber]) -> Bool

    private let input = DispatchQueue(label: "nelan.tunnel.input", qos: .userInitiated)
    private let output = DispatchQueue(label: "nelan.tunnel.output", qos: .userInitiated)
    private let lock = NSLock()
    private var closed = false
    private let read: Read
    private let write: Write
    private let failed: () -> Void

    init(read: @escaping Read, write: @escaping Write, failed: @escaping () -> Void) {
        self.read = read
        self.write = write
        self.failed = failed
    }

    func start() {
        input.async { self.readBatch() }
        output.async { self.receive() }
    }

    // Called from control only. Invalidate outstanding read callbacks, then
    // drain both C entry points before another session can own the library.
    func stop() {
        lock.withLock { closed = true }
        input.sync {}
        output.sync {}
    }

    private var active: Bool { lock.withLock { !closed } }

    private func fail() {
        let notify = lock.withLock {
            if closed { return false }
            closed = true
            return true
        }
        if notify { failed() }
    }

    private func readBatch() {
        guard active else { return }
        read { [weak self] packets, families in
            guard let self else { return }
            self.input.async {
                for (packet, family) in zip(packets, families) {
                    guard self.active else { return }
                    guard family.int32Value == AF_INET, (20...Self.mtu).contains(packet.count),
                          packet.first.map({ $0 >> 4 }) == 4 else { continue }
                    let n = packet.withUnsafeBytes { bytes in
                        NelanWritePacket(bytes.bindMemory(to: UInt8.self).baseAddress, Int32(bytes.count))
                    }
                    // Unsupported protocols and the reload barrier drop a
                    // packet (0). A malformed datagram (-2) is also local.
                    if n == 0 || n == -2 { continue }
                    if n != packet.count { self.fail(); return }
                }
                self.readBatch()
            }
        }
    }

    private func receive() {
        var buffer = [UInt8](repeating: 0, count: Self.mtu)
        let family = [NSNumber(value: AF_INET)]
        while active {
            let n = Int(NelanReadPacket(&buffer, Int32(Self.mtu), 200))
            if n == 0 { continue }
            guard active else { return }
            guard (20...Self.mtu).contains(n), buffer[0] >> 4 == 4 else { fail(); return }
            // Bridge a copy. The next core read immediately reuses buffer.
            let written = autoreleasepool {
                write([Data(buffer.prefix(n))], family)
            }
            if !written { fail(); return }
        }
    }
}

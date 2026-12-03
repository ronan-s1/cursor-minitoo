import EventKit
import Foundation

struct CalendarEventOut: Encodable {
    let id: String
    let title: String
    let calendar: String
    let start: String
    let end: String
}

struct CalendarOutput: Encodable {
    let ok: Bool
    let events: [CalendarEventOut]?
    let error: String?
}

func writeJSON(_ out: CalendarOutput) {
    let encoder = JSONEncoder()
    if let data = try? encoder.encode(out), let str = String(data: data, encoding: .utf8) {
        print(str)
    }
}

func parseWindowSeconds() -> TimeInterval {
    let args = CommandLine.arguments
    var i = 1
    while i < args.count {
        if args[i] == "--window-seconds", i + 1 < args.count, let v = Double(args[i + 1]), v > 0 {
            return v
        }
        i += 1
    }
    return 120
}

func requestCalendarAccess(store: EKEventStore) -> (Bool, String?) {
    let status = EKEventStore.authorizationStatus(for: .event)
    if #available(macOS 14.0, *) {
        if status == .fullAccess {
            return (true, nil)
        }
        if status == .denied || status == .restricted {
            return (false, "calendar access denied (grant access in System Settings > Privacy & Security > Calendars)")
        }
        let sem = DispatchSemaphore(value: 0)
        var granted = false
        var errMsg: String?
        store.requestFullAccessToEvents { ok, err in
            granted = ok
            if let err = err {
                errMsg = err.localizedDescription
            }
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + 30)
        if !granted && errMsg == nil {
            errMsg = "calendar access not granted"
        }
        return (granted, errMsg)
    } else {
        if status == .authorized {
            return (true, nil)
        }
        if status == .denied || status == .restricted {
            return (false, "calendar access denied")
        }
        let sem = DispatchSemaphore(value: 0)
        var granted = false
        var errMsg: String?
        store.requestAccess(to: .event) { ok, err in
            granted = ok
            if let err = err {
                errMsg = err.localizedDescription
            }
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + 30)
        if !granted && errMsg == nil {
            errMsg = "calendar access not granted"
        }
        return (granted, errMsg)
    }
}

let store = EKEventStore()
let (granted, accessErr) = requestCalendarAccess(store: store)
if !granted {
    writeJSON(CalendarOutput(ok: false, events: nil, error: accessErr ?? "calendar access denied"))
    exit(1)
}

let now = Date()
let window = parseWindowSeconds()
let startRange = now.addingTimeInterval(-60)
let endRange = now.addingTimeInterval(window)

let predicate = store.predicateForEvents(withStart: startRange, end: endRange, calendars: nil)
let rawEvents = store.events(matching: predicate)

let iso = ISO8601DateFormatter()
iso.formatOptions = [.withInternetDateTime]

var outEvents: [CalendarEventOut] = []
for ev in rawEvents {
    if ev.isAllDay {
        continue
    }
    if ev.status == .canceled {
        continue
    }
    if let attendees = ev.attendees {
        if attendees.contains(where: { $0.isCurrentUser && $0.participantStatus == .declined }) {
            continue
        }
    }
    let startDate = ev.startDate ?? now
    let endDate = ev.endDate ?? startDate
    let title = (ev.title ?? "Meeting").trimmingCharacters(in: .whitespacesAndNewlines)
    let calName = (ev.calendar?.title ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    let baseID = ev.eventIdentifier ?? title
    let occurrenceID = "\(baseID)@\(Int(startDate.timeIntervalSince1970))"

    outEvents.append(CalendarEventOut(
        id: occurrenceID,
        title: title.isEmpty ? "Meeting" : title,
        calendar: calName,
        start: iso.string(from: startDate),
        end: iso.string(from: endDate)
    ))
}

outEvents.sort { $0.start < $1.start }
writeJSON(CalendarOutput(ok: true, events: outEvents, error: nil))

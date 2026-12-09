// Wisp: posts wisp's notifications with Wisp, the mascot, as the
// icon, and on a click runs the command they carry (tmux switch-client to
// the agent's pane) and brings the terminal forward.
//
//   wisp-notifier --title T --message M [--subtitle S] [--mood needs-you|done|failed]
//               [--group G] [--activate <bundle id>] [--run <command…>]
//
// Launched by macOS when a notification is clicked, it gets the click
// through its delegate, acts on it and quits.
import AppKit
import UserNotifications

struct Post {
    var title = "", subtitle = "", message = "", mood = "", group = "", activate = ""
    var run: [String] = []
}

func parse(_ args: [String]) -> Post? {
    guard !args.isEmpty else { return nil }
    var p = Post()
    var i = 0
    while i < args.count {
        let a = args[i]
        if a == "--run" {
            p.run = Array(args[(i + 1)...])
            break
        }
        guard i + 1 < args.count else { fail("\(a) needs a value") }
        let v = args[i + 1]
        switch a {
        case "--title": p.title = v
        case "--subtitle": p.subtitle = v
        case "--message": p.message = v
        case "--mood": p.mood = v
        case "--group": p.group = v
        case "--activate": p.activate = v
        default: fail("unknown flag \(a)")
        }
        i += 2
    }
    return p
}

func fail(_ msg: String) -> Never {
    FileHandle.standardError.write("wisp-notifier: \(msg)\n".data(using: .utf8)!)
    exit(1)
}

final class Delegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    let post: Post?
    init(post: Post?) { self.post = post }

    func applicationWillFinishLaunching(_ notification: Notification) {
        // Set before launch finishes, so a click that launched us is delivered.
        UNUserNotificationCenter.current().delegate = self
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        guard let post else {
            // Launched by a click: the response comes to the delegate.
            DispatchQueue.main.asyncAfter(deadline: .now() + 10) { exit(0) }
            return
        }
        send(post)
    }

    func send(_ p: Post) {
        let center = UNUserNotificationCenter.current()
        center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
            guard granted else {
                fail("notifications are off for Wisp: turn them on in System Settings → Notifications → Wisp")
            }
            let c = UNMutableNotificationContent()
            c.title = p.title
            c.subtitle = p.subtitle
            c.body = p.message
            c.threadIdentifier = "wisp"
            c.userInfo = ["run": p.run, "activate": p.activate]
            if !p.mood.isEmpty, let url = Bundle.main.url(forResource: "wisp-\(p.mood)", withExtension: "png") {
                // An attachment's file is moved into the notification store: hand it a copy.
                let copy = FileManager.default.temporaryDirectory
                    .appendingPathComponent("wisp-\(UUID().uuidString).png")
                if (try? FileManager.default.copyItem(at: url, to: copy)) != nil,
                   let a = try? UNNotificationAttachment(identifier: "wisp", url: copy) {
                    c.attachments = [a]
                }
            }
            // The same id replaces the pane's earlier notification.
            let id = p.group.isEmpty ? UUID().uuidString : p.group
            center.removeDeliveredNotifications(withIdentifiers: [id])
            center.add(UNNotificationRequest(identifier: id, content: c, trigger: nil)) { err in
                if let err { fail("\(err.localizedDescription)") }
                exit(0)
            }
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler done: @escaping () -> Void) {
        let info = response.notification.request.content.userInfo
        if response.actionIdentifier == UNNotificationDefaultActionIdentifier {
            if let run = info["run"] as? [String], let exe = run.first {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: exe)
                p.arguments = Array(run.dropFirst())
                try? p.run()
                p.waitUntilExit()
            }
            if let id = info["activate"] as? String, !id.isEmpty,
               let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) {
                NSWorkspace.shared.openApplication(at: url, configuration: NSWorkspace.OpenConfiguration())
            }
        }
        done()
        DispatchQueue.main.asyncAfter(deadline: .now() + 1) { exit(0) }
    }

    // Show it even if Wisp happens to be frontmost.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .list, .sound])
    }
}

let app = NSApplication.shared
let delegate = Delegate(post: parse(Array(CommandLine.arguments.dropFirst())))
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()

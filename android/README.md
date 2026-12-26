# HCR Remote for Android

The Kotlin client shows active HCR tasks on one SSH host and lets you open a project under the SSH user's home. It uses a single SSH exec channel without a PTY. The only remote command is `hcr connect`. It never sends a project path to a shell.

## Prepare the computer

1. Build HCR from this branch on the computer where your tasks run. From the repository root, run `go build -o .bin/hcr ./app/hcr`. Install it on the SSH account's non-interactive PATH or use the absolute path in the forced command below. Keep the executable in place.
2. Enable SSH for that user and start Herdr Core with `hc server start`. Check that `hcr ls` in the SSH login sees the intended session. An alternate session may require setting `HC_SESSION` or `HC_SOCKET` in the forced command.
3. Make the host reachable from your phone over your network or VPN.

## Pair the phone

Open HCR Remote. It generates an RSA key in Android Keystore and displays its OpenSSH public key. **Copy key** and **Share** both export the public line. The key stays the same across launches. Uninstalling or clearing the app data can invalidate it.

On the laptop, append one line to `~/.ssh/authorized_keys` for the SSH user. Use the actual absolute path to the new binary and paste the complete public key in place of the sample key. Keep the prefix and key on one line.

```text
restrict,command="/home/alex/.local/bin/hcr connect" ssh-rsa AAAA... hcr-android
```

OpenSSH's `restrict` disables forwarding and PTYs. The forced command confines this key to the read-only interface. A bare key normally grants shell access. Protect `~/.ssh` and `authorized_keys` with modes 700 and 600 respectively. Remove the line to revoke future access.

Enter the host, SSH username and port, then tap **Connect**. On the first connection compare the displayed SHA256 fingerprint with the matching host key on the laptop, for example:

```sh
ssh-keygen -lf /etc/ssh/ssh_host_ecdsa_key.pub -E sha256
```

Use the matching RSA or Ed25519 public key file if the dialog reports a different algorithm. The app remembers the fingerprint per host and port and refuses a changed key.

## Use the dashboard

- **Machine** shows active and pending HCR-managed tasks in the host's Core session. It excludes other machines linked through Core and ordinary foreground processes.
- Enter `projects/frontend` and tap **Open project** to see tasks in `~/projects/frontend`, including idle public definitions and their latest status. Use `.` for a Taskfile in your home directory. The folder must contain its own Taskfile. Use trusted projects, since the Taskfile can include other files.
- Task state updates arrive automatically. Open the project again after editing the Taskfile to reload its definitions. A failed selection leaves the previous view subscribed.
- Leaving the app closes SSH. Returning to the same activity reconnects to the machine view. **Disconnect** ends monitoring. Running tasks stay alive in Core.

## Build and test

Open the `android` directory in Android Studio, or install JDK 17 or 21 and Android SDK 35, set `ANDROID_HOME`, and run from this directory:

```sh
./gradlew :app:assembleDebug :app:testDebugUnitTest
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

The app requires Android 9 or newer. A locally generated debug signing key differs from the one used for a downloaded debug build. Replacing an installation signed with another key requires uninstalling the old build and pairing the new phone key.

## Stdio protocol

Run `ssh -T user@host 'hcr connect'` and send one JSON-RPC 2.0 object per line. Use a request ID for every call. The server accepts individual requests up to the Go scanner limit (64 KiB including the newline). It writes only protocol messages to stdout. Diagnostics go to stderr.

```jsonl
{"jsonrpc":"2.0","id":1,"method":"task.subscribe","params":{}}
{"jsonrpc":"2.0","id":2,"method":"task.list","params":{"directory":"projects/frontend"}}
{"jsonrpc":"2.0","id":3,"method":"task.subscribe","params":{"directory":"projects/frontend"}}
```

Both methods return a full snapshot. Omit `directory` or use an empty string to select the host. A successful subscription replaces the previous one on that channel. A list request leaves it unchanged. Later `task.updated` notifications carry the full replacement snapshot in `params`.

```jsonl
{"jsonrpc":"2.0","id":1,"result":{"directory":"","tasks":[]}}
{"jsonrpc":"2.0","method":"task.updated","params":{"directory":"","tasks":[{"project":"/home/alex/projects/frontend","name":"serve","address":"t7","status":"Running","active":true}]}}
```

Task entries may also include `description` and `detail`. Concurrent instances can share a name, so preserve individual rows. Close stdin to unsubscribe and exit. On transport or Core failure, reconnect and subscribe again for a fresh snapshot.

# Like4LikesTool

Desktop app for Windows that earns coins on [like4likes](https://web.like4likes.com) by doing tasks with your Facebook
accounts. Accounts sign in with an access token or a cookie (no browser needed), each with an optional proxy.

## Download

Get the latest installer or portable executable from the like4likes download page:
`https://web.like4likes.com/download` (link placeholder until the page is live). Every release also lists a
`sha256sums.txt` file so you can verify your download.

The installer needs no administrator rights. It installs to `%LOCALAPPDATA%\Programs\Like4LikesTool`, adds a Start menu
and a desktop shortcut, and can be removed from Windows "Installed apps". `Like4LikesTool-amd64-installer.exe /S`
installs silently and then starts the app. The app needs the WebView2 runtime, which Windows 11 already includes.

The app checks for a new version when it starts and every 6 hours. When one is out, a banner above the account list
offers **Update now**: the app stops the accounts (jobs in hand finish first), installs the new version in the same
folder and starts it again.

### Uninstalling

Uninstalling removes the app, its shortcuts and its entry in "Installed apps". It keeps your accounts and settings in
`%APPDATA%\Like4LikesTool`, so a later install picks them up again. To remove them too, delete that folder after
uninstalling (paste `%APPDATA%\Like4LikesTool` into the File Explorer address bar to open it).

## First run

1. Open your like4likes account, go to the API page and copy your API token.
2. Start the app and paste the token. The app shows your name and balance once it connects.

## Adding accounts

Press **Add accounts**, paste one account per line (or import a text/CSV file) and pick a format:

| Format | Example |
| --- | --- |
| Auto-detect (recommended) | finds token, cookie and proxy anywhere in the line |
| `token\|proxy` | `EAAAAU...\|1.2.3.4:8080` |
| `cookie\|proxy` | `c_user=...; xs=...\|1.2.3.4:8080` |
| `uid\|password\|2fa\|cookie\|token\|proxy` | account shop export |
| `email\|password\|cookie\|proxy` | |
| Custom | choose a role for each column |

Separators between columns can be `|`, `;`, `,` or a tab. The proxy is optional and can be written as `ip:port`,
`host:port:user:pass`, `user:pass@ip:port`, `http://...` or `socks5://...`. A host name (instead of an IP address) is
read without a prefix only in the `host:port:user:pass` form; other host-name forms must start with `http://` or
`socks5://`. Lines the app cannot read are listed in the dialog with the reason.

## Running accounts

- **Run all** starts every account that is ready; **Stop all** stops them.
- Each row has its own start/stop button, so you can run a single account.
- Choose which job types to do (Follow, Like page, Reactions, Comments, Shares) and the pace in the Run settings panel (accounts at once, delay between jobs, jobs per account each day).
- Open an account to give it its own job types, daily limit or proxy.
- The live feed shows each job and its result; the balance updates as like4likes credits tasks.

## Privacy

Tokens, cookies, passwords and settings stay on your PC, in `%APPDATA%\Like4LikesTool`. They are sent only to Facebook
(and to your own proxy, if you set one). like4likes receives your API token, the account IDs you add and the result of
each task. Log files never contain more than the first characters of a token or cookie.

## Disclaimer

Automating actions on Facebook can lead to checkpoints, restrictions or bans of the accounts you use. Use this software
at your own risk. It is provided as is, without warranty, and is not affiliated with Facebook or Meta.

## Build from source

Requirements: Go 1.24+, Node 22, the [Wails CLI](https://wails.io) v2.10.2
(`go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2`) and the WebView2 runtime. [NSIS](https://nsis.sourceforge.io)
is needed only for the installer.

```
wails build -trimpath
```

The executable is written to `build/bin/Like4LikesTool.exe`. Always build with `-trimpath`, otherwise the executable
contains the path of your checkout. Add `-nsis` to also build the installer, and
`-ldflags "-X main.version=1.2.3"` to set the version the app reports (local builds report `dev`).

Checks run by CI (see `.github/workflows/ci.yml`):

```
cd frontend && npm ci && npm run check && npm run build && cd ..
go vet ./...
go test -race ./...
go run ./tools/guard
```

`go:embed` needs `frontend/dist`, so build the frontend before `go vet` on a fresh clone. Use `wails dev` for live
development. Pushing a tag such as `v0.1.0` (it must match `productVersion` in `wails.json`) publishes a release with
the executable, the installer and `sha256sums.txt`.

## Built with

Go and [Wails](https://wails.io).

## License

[MIT](LICENSE)

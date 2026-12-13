# Like4LikesTool

Desktop app for Windows that earns coins on [like4likes](https://web.like4likes.com) by doing tasks with your Facebook
accounts. Accounts sign in with an access token or a cookie (no browser needed), each with an optional proxy.

> Work in progress. The first release is not out yet.

## How it works

1. Paste your like4likes API token (find it on the site's API page).
2. Add your Facebook accounts: one token or cookie per line, optionally followed by `|proxy`.
3. Press **Run all**, or start and stop single accounts.

The app asks like4likes for tasks, does them on Facebook, reports the result and like4likes credits your balance.

## Your data

Tokens, cookies and settings are stored only on your computer (`%APPDATA%\Like4LikesTool`). The app sends your Facebook
tokens and cookies to Facebook only. like4likes receives just the account IDs you add.

Automating actions on Facebook can lead to restrictions on your accounts. Use it at your own risk.

## Build

Requirements: Go 1.24+, Node 20+, the [Wails CLI](https://wails.io) v2.10 (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2`)
and the WebView2 runtime (bundled with Windows 11).

```
wails build
```

The executable is written to `build/bin/Like4LikesTool.exe`. Use `wails dev` for live development.

On a fresh clone, run `wails build` (or `npm run build` in `frontend/`) before `go vet`, because `go:embed` needs `frontend/dist`.

## Built with

Go and [Wails](https://wails.io).

## License

[MIT](LICENSE)

This folder is staged with mycelium-node.exe and mycelium-tray.exe by
scripts/build-installer.ps1 before `go build` runs. The binaries
themselves are not checked into git; this README is the placeholder so
the //go:embed directive in main.go always has at least one file to
match, allowing `go build ./...` from the module root to succeed even
without staged binaries (the resulting Mycelium-Setup.exe just won't
have any binaries to extract).

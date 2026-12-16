module avcs/desktop

go 1.27

require (
	avcs v0.0.0
	github.com/stretchr/testify v1.12.1
	github.com/wailsapp/wails/v3 v3.1.0
	golang.org/x/sys v0.51.0
	gopkg.in/natefinch/lumberjack.v2 v2.2.1
)

require (
	git.sr.ht/~jackmordaunt/go-toast/v2 v2.0.3 // indirect
	github.com/Microsoft/go-winio v0.6.4 // indirect
	github.com/coder/websocket v1.8.16 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/zeebo/blake3 v0.3.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/term v0.46.0 // indirect
)

// The main module of the repository; go.work covers it, this line covers builds without it.
replace avcs => ../

// The npm packages may hold Go files; they are not part of the module.
ignore ./frontend/node_modules

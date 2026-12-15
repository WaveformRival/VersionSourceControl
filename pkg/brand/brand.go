// Package brand centralizes product names, default ports and well-known paths
// (see docs/plan/00-overview.md §7). Rename the product here and nowhere else.
package brand

// Product and module names.
const (
	// ProductName is the human-readable product name.
	ProductName = "AVCS"
	// GoModule is the main Go module path.
	GoModule = "avcs"
	// GoModuleDesktop is the Go module path of the desktop application.
	GoModuleDesktop = "avcs/desktop"
)

// Binary base names (without the platform suffix).
const (
	// ServerName is the base name of the server binary.
	ServerName = "avcs-server"
	// AgentName is the base name of the background agent binary.
	AgentName = "avcs-agent"
	// DesktopName is the base name of the desktop application binary.
	DesktopName = "avcs-desktop"
	// DevName is the base name of the internal developer utility.
	DevName = "avcs-dev"
)

// Windows executable file names.
const (
	// ServerExe is the server executable file name on Windows.
	ServerExe = ServerName + ".exe"
	// AgentExe is the agent executable file name on Windows.
	AgentExe = AgentName + ".exe"
	// DesktopExe is the desktop executable file name on Windows.
	DesktopExe = DesktopName + ".exe"
	// DevExe is the developer utility executable file name on Windows.
	DevExe = DevName + ".exe"
)

// Unreal Engine plugin names.
const (
	// PluginName is the name of the Unreal Engine plugin.
	PluginName = "AVCSSourceControl"
	// ProviderName is the source control provider name shown in Unreal Editor.
	ProviderName = "AVCS"
)

// Workspace, client data and registry names.
const (
	// WorkspaceDir is the service directory inside a working copy.
	WorkspaceDir = ".avcs"
	// IgnoreFile is the name of the ignore file in a working copy.
	IgnoreFile = ".avcsignore"
	// ClientDataDirName is the folder name under %LOCALAPPDATA% that holds client data.
	ClientDataDirName = "AVCS"
	// RegistryKey is the key path under HKEY_CURRENT_USER used by the client.
	RegistryKey = `Software\AVCS`
)

// Network and token defaults.
const (
	// DefaultServerPort is the default HTTPS port of the server.
	DefaultServerPort = 7443
	// TokenPrefix is the prefix of every access token issued by the server.
	TokenPrefix = "avcs_"
)

// Version is the product version in SemVer form. The build overrides it with
// -ldflags "-X avcs/pkg/brand.Version=<version>".
var Version = "0.0.0-dev"

// VersionString returns the line printed by "<binary> version".
func VersionString(binary string) string {
	return binary + " " + Version
}

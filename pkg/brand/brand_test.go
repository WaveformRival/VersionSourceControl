package brand

import "testing"

func TestConstants(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"ProductName", ProductName, "AVCS"},
		{"GoModule", GoModule, "avcs"},
		{"GoModuleDesktop", GoModuleDesktop, "avcs/desktop"},
		{"ServerExe", ServerExe, "avcs-server.exe"},
		{"AgentExe", AgentExe, "avcs-agent.exe"},
		{"DesktopExe", DesktopExe, "avcs-desktop.exe"},
		{"DevExe", DevExe, "avcs-dev.exe"},
		{"PluginName", PluginName, "AVCSSourceControl"},
		{"ProviderName", ProviderName, "AVCS"},
		{"WorkspaceDir", WorkspaceDir, ".avcs"},
		{"IgnoreFile", IgnoreFile, ".avcsignore"},
		{"ClientDataDirName", ClientDataDirName, "AVCS"},
		{"RegistryKey", RegistryKey, `Software\AVCS`},
		{"TokenPrefix", TokenPrefix, "avcs_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
	if DefaultServerPort != 7443 {
		t.Errorf("DefaultServerPort = %d, want 7443", DefaultServerPort)
	}
}

func TestVersionDefault(t *testing.T) {
	// Tests are built without -ldflags, so the default must be in effect.
	if Version != "0.0.0-dev" {
		t.Errorf("Version = %q, want %q", Version, "0.0.0-dev")
	}
}

func TestVersionString(t *testing.T) {
	if got, want := VersionString(ServerName), "avcs-server "+Version; got != want {
		t.Errorf("VersionString = %q, want %q", got, want)
	}
}

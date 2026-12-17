package elevate

import (
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestShellExecuteInfoHasTheSizeOfWindows(t *testing.T) {
	require.Equal(t, uintptr(112), unsafe.Sizeof(shellExecuteInfo{}), "SHELLEXECUTEINFOW on amd64")
}

func TestCommandLineKeepsArgumentsApart(t *testing.T) {
	args := []string{"--install-plugin", "--src", `C:\Program Files\AVCS\a b`, "--dst", `D:\UE\`}
	line, err := windows.UTF16PtrFromString("x.exe " + commandLine(args))
	require.NoError(t, err)
	var n int32
	argv, err := windows.CommandLineToArgv(line, &n)
	require.NoError(t, err)
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(argv))) }() // test memory
	got := []string{}
	for i := int32(1); i < n; i++ {
		got = append(got, windows.UTF16ToString(argv[i][:]))
	}
	require.Equal(t, args, got)
}

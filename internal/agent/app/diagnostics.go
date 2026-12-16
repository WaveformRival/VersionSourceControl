package app

import (
	"os"
	"path/filepath"
	"strings"

	"avcs/internal/agent/config"
	"avcs/internal/agent/diagnostics"
	"avcs/internal/agent/rpc"
	"avcs/internal/agent/store"
	"avcs/pkg/rpcproto"
)

// registerDiagnostics adds agent.diagnostics (04 §12).
func registerDiagnostics(srv *rpc.Server, cfg *config.Config, st *store.Store) {
	srv.Handle(rpcproto.MethodAgentDiagnostics, func(c *rpc.Call) (any, error) {
		var p rpcproto.DiagnosticsParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		dest := filepath.Clean(p.DestPath)
		if !filepath.IsAbs(dest) {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "dest_path: нужен полный путь к zip-файлу")
		}
		// The agent's own files must not be replaced by the archive.
		if rel, err := filepath.Rel(cfg.Home, dest); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "dest_path: выберите папку вне данных агента")
		}
		if info, err := os.Stat(filepath.Dir(dest)); err != nil || !info.IsDir() {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "dest_path: папка не найдена")
		}
		src := diagnostics.Sources{DB: st.DB(), LogsDir: filepath.Join(cfg.Home, config.LogsDir), TempDir: cfg.Home}
		if err := diagnostics.Write(c.Context, src, dest); err != nil {
			return nil, err
		}
		return rpcproto.WrittenPathResult{WrittenPath: dest}, nil
	})
}

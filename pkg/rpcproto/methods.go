package rpcproto

// Methods of the agent (04 §12).
const (
	MethodAgentHello           = "agent.hello"
	MethodAgentShutdown        = "agent.shutdown"
	MethodAgentSettingsGet     = "agent.settings.get"
	MethodAgentSettingsSet     = "agent.settings.set"
	MethodAgentDiagnostics     = "agent.diagnostics"
	MethodAuthServers          = "auth.servers"
	MethodAuthProbe            = "auth.probe"
	MethodAuthTrustCert        = "auth.trust_certificate"
	MethodAuthLogin            = "auth.login"
	MethodAuthChangePassword   = "auth.change_password"
	MethodAuthLogout           = "auth.logout"
	MethodAuthRemoveServer     = "auth.remove_server"
	MethodServerCall           = "server.call"
	MethodReposList            = "repos.list"
	MethodReposBranches        = "repos.branches"
	MethodWorkspaceList        = "workspace.list"
	MethodWorkspaceAdoptPrev   = "workspace.adopt_preview"
	MethodWorkspaceCreate      = "workspace.create"
	MethodWorkspaceFind        = "workspace.find"
	MethodWorkspaceInfo        = "workspace.info"
	MethodWorkspaceRefresh     = "workspace.refresh"
	MethodWorkspaceRemove      = "workspace.remove"
	MethodStatusGet            = "status.get"
	MethodChangesList          = "changes.list"
	MethodIncomingList         = "incoming.list"
	MethodSyncRun              = "sync.run"
	MethodCommitCreate         = "commit.create"
	MethodCommitDiscardPending = "commit.discard_pending"
	MethodLocksList            = "locks.list"
	MethodLocksAcquire         = "locks.acquire"
	MethodLocksRelease         = "locks.release"
	MethodChangesRevert        = "changes.revert"
	MethodChangesExclude       = "changes.exclude"
	MethodChangesInclude       = "changes.include"
	MethodConflictsResolve     = "conflicts.resolve"
	MethodHistoryList          = "history.list"
	MethodHistoryCommit        = "history.commit"
	MethodFilesExportRevision  = "files.export_revision"
	MethodBranchesList         = "branches.list"
	MethodBranchesCreate       = "branches.create"
	MethodBranchesSwitch       = "branches.switch"
	MethodOpsCancel            = "ops.cancel"
	MethodOpsList              = "ops.list"
	MethodEventsSubscribe      = "events.subscribe"
)

// Methods returns every method in the order of the table in 04 §12.
func Methods() []string {
	return []string{
		MethodAgentHello, MethodAgentShutdown, MethodAgentSettingsGet, MethodAgentSettingsSet,
		MethodAgentDiagnostics, MethodAuthServers, MethodAuthProbe, MethodAuthTrustCert,
		MethodAuthLogin, MethodAuthChangePassword, MethodAuthLogout, MethodAuthRemoveServer,
		MethodServerCall, MethodReposList, MethodReposBranches, MethodWorkspaceList,
		MethodWorkspaceAdoptPrev, MethodWorkspaceCreate, MethodWorkspaceFind, MethodWorkspaceInfo,
		MethodWorkspaceRefresh, MethodWorkspaceRemove, MethodStatusGet, MethodChangesList,
		MethodIncomingList, MethodSyncRun, MethodCommitCreate, MethodCommitDiscardPending, MethodLocksList, MethodLocksAcquire,
		MethodLocksRelease, MethodChangesRevert, MethodChangesExclude, MethodChangesInclude,
		MethodConflictsResolve, MethodHistoryList, MethodHistoryCommit, MethodFilesExportRevision,
		MethodBranchesList, MethodBranchesCreate, MethodBranchesSwitch, MethodOpsCancel,
		MethodOpsList, MethodEventsSubscribe,
	}
}

// IsLong reports whether the method is a long operation: it takes an op_id,
// reports progress and can be canceled with ops.cancel (the "Длинный" column
// of 04 §12). The kind of such an operation in op_finished is the method name.
func IsLong(method string) bool {
	switch method {
	case MethodWorkspaceAdoptPrev, MethodWorkspaceCreate, MethodWorkspaceRefresh, MethodSyncRun,
		MethodCommitCreate, MethodChangesRevert, MethodConflictsResolve, MethodFilesExportRevision,
		MethodBranchesSwitch:
		return true
	}
	return false
}

// Client is the kind of a program that talks to the agent (agent.hello).
type Client string

// Kinds of clients.
const (
	ClientDesktop  Client = "desktop"
	ClientUEPlugin Client = "ue-plugin"
	ClientDev      Client = "dev"
)

// Valid reports whether c is a known kind of client.
func (c Client) Valid() bool {
	return c == ClientDesktop || c == ClientUEPlugin || c == ClientDev
}

// AllowedFor reports whether a client of kind c may call method (04 §11.5).
// agent.shutdown, server.call and agent.settings.set are only for the
// desktop app and avcs-dev. A connection that has not sent agent.hello has
// no kind; pass "" and it is treated like the plugin, the least privileged one.
func AllowedFor(method string, c Client) bool {
	switch method {
	case MethodAgentShutdown, MethodServerCall, MethodAgentSettingsSet, MethodCommitDiscardPending:
		return c == ClientDesktop || c == ClientDev
	}
	return true
}

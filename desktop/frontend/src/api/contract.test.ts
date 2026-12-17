// The contract between the agent and the frontend (05 §1.2): every golden JSON
// of pkg/rpcproto must fit its type, or `tsc` fails.
import { expect, test } from 'vitest'

import adoptPreviewResultJson from '../../../../pkg/rpcproto/testdata/rpc/adopt_preview_result.json'
import authChangePasswordParamsJson from '../../../../pkg/rpcproto/testdata/rpc/auth_change_password_params.json'
import authLoginParamsJson from '../../../../pkg/rpcproto/testdata/rpc/auth_login_params.json'
import authLoginResultJson from '../../../../pkg/rpcproto/testdata/rpc/auth_login_result.json'
import authProbeResultJson from '../../../../pkg/rpcproto/testdata/rpc/auth_probe_result.json'
import authServersResultJson from '../../../../pkg/rpcproto/testdata/rpc/auth_servers_result.json'
import branchJson from '../../../../pkg/rpcproto/testdata/rpc/branch.json'
import branchesCreateParamsJson from '../../../../pkg/rpcproto/testdata/rpc/branches_create_params.json'
import branchesResultJson from '../../../../pkg/rpcproto/testdata/rpc/branches_result.json'
import branchesSwitchParamsJson from '../../../../pkg/rpcproto/testdata/rpc/branches_switch_params.json'
import busyDetailsJson from '../../../../pkg/rpcproto/testdata/rpc/busy_details.json'
import certChangedDetailsJson from '../../../../pkg/rpcproto/testdata/rpc/cert_changed_details.json'
import certUntrustedDetailsJson from '../../../../pkg/rpcproto/testdata/rpc/cert_untrusted_details.json'
import changesResultJson from '../../../../pkg/rpcproto/testdata/rpc/changes_result.json'
import commitParamsJson from '../../../../pkg/rpcproto/testdata/rpc/commit_params.json'
import commitResultJson from '../../../../pkg/rpcproto/testdata/rpc/commit_result.json'
import commitResultNothingJson from '../../../../pkg/rpcproto/testdata/rpc/commit_result_nothing.json'
import diagnosticsParamsJson from '../../../../pkg/rpcproto/testdata/rpc/diagnostics_params.json'
import discardPendingResultJson from '../../../../pkg/rpcproto/testdata/rpc/discard_pending_result.json'
import emptyJson from '../../../../pkg/rpcproto/testdata/rpc/empty.json'
import endpointJson from '../../../../pkg/rpcproto/testdata/rpc/endpoint.json'
import errorJson from '../../../../pkg/rpcproto/testdata/rpc/error.json'
import errorCodesJson from '../../../../pkg/rpcproto/testdata/rpc/error_codes.json'
import eventConnectionJson from '../../../../pkg/rpcproto/testdata/rpc/event_connection.json'
import eventNotificationJson from '../../../../pkg/rpcproto/testdata/rpc/event_notification.json'
import eventNotificationServerJson from '../../../../pkg/rpcproto/testdata/rpc/event_notification_server.json'
import eventOpFinishedJson from '../../../../pkg/rpcproto/testdata/rpc/event_op_finished.json'
import eventOpFinishedFailedJson from '../../../../pkg/rpcproto/testdata/rpc/event_op_finished_failed.json'
import eventServerEventJson from '../../../../pkg/rpcproto/testdata/rpc/event_server_event.json'
import eventWorkspaceChangedJson from '../../../../pkg/rpcproto/testdata/rpc/event_workspace_changed.json'
import eventWorkspaceChangedAllJson from '../../../../pkg/rpcproto/testdata/rpc/event_workspace_changed_all.json'
import exportRevisionParamsJson from '../../../../pkg/rpcproto/testdata/rpc/export_revision_params.json'
import failureJson from '../../../../pkg/rpcproto/testdata/rpc/failure.json'
import fileStatusJson from '../../../../pkg/rpcproto/testdata/rpc/file_status.json'
import fileStatusUntrackedJson from '../../../../pkg/rpcproto/testdata/rpc/file_status_untracked.json'
import helloParamsJson from '../../../../pkg/rpcproto/testdata/rpc/hello_params.json'
import helloResultJson from '../../../../pkg/rpcproto/testdata/rpc/hello_result.json'
import historyCommitParamsJson from '../../../../pkg/rpcproto/testdata/rpc/history_commit_params.json'
import historyCommitResultJson from '../../../../pkg/rpcproto/testdata/rpc/history_commit_result.json'
import historyListParamsJson from '../../../../pkg/rpcproto/testdata/rpc/history_list_params.json'
import historyListResultJson from '../../../../pkg/rpcproto/testdata/rpc/history_list_result.json'
import incomingResultJson from '../../../../pkg/rpcproto/testdata/rpc/incoming_result.json'
import locksAcquireParamsJson from '../../../../pkg/rpcproto/testdata/rpc/locks_acquire_params.json'
import locksListParamsJson from '../../../../pkg/rpcproto/testdata/rpc/locks_list_params.json'
import locksReleaseParamsJson from '../../../../pkg/rpcproto/testdata/rpc/locks_release_params.json'
import locksReleaseResultJson from '../../../../pkg/rpcproto/testdata/rpc/locks_release_result.json'
import locksResultJson from '../../../../pkg/rpcproto/testdata/rpc/locks_result.json'
import opCancelParamsJson from '../../../../pkg/rpcproto/testdata/rpc/op_cancel_params.json'
import opsResultJson from '../../../../pkg/rpcproto/testdata/rpc/ops_result.json'
import pathsDetailsJson from '../../../../pkg/rpcproto/testdata/rpc/paths_details.json'
import pendingCommitDetailsJson from '../../../../pkg/rpcproto/testdata/rpc/pending_commit_details.json'
import pathsParamsJson from '../../../../pkg/rpcproto/testdata/rpc/paths_params.json'
import progressJson from '../../../../pkg/rpcproto/testdata/rpc/progress.json'
import reposBranchesParamsJson from '../../../../pkg/rpcproto/testdata/rpc/repos_branches_params.json'
import reposResultJson from '../../../../pkg/rpcproto/testdata/rpc/repos_result.json'
import resolveParamsJson from '../../../../pkg/rpcproto/testdata/rpc/resolve_params.json'
import resolveResultJson from '../../../../pkg/rpcproto/testdata/rpc/resolve_result.json'
import revertParamsJson from '../../../../pkg/rpcproto/testdata/rpc/revert_params.json'
import revertResultJson from '../../../../pkg/rpcproto/testdata/rpc/revert_result.json'
import revisionJson from '../../../../pkg/rpcproto/testdata/rpc/revision.json'
import revisionMovedJson from '../../../../pkg/rpcproto/testdata/rpc/revision_moved.json'
import serverCallParamsJson from '../../../../pkg/rpcproto/testdata/rpc/server_call_params.json'
import serverCallResultJson from '../../../../pkg/rpcproto/testdata/rpc/server_call_result.json'
import serverParamsJson from '../../../../pkg/rpcproto/testdata/rpc/server_params.json'
import settingsJson from '../../../../pkg/rpcproto/testdata/rpc/settings.json'
import settingsPatchJson from '../../../../pkg/rpcproto/testdata/rpc/settings_patch.json'
import statusParamsJson from '../../../../pkg/rpcproto/testdata/rpc/status_params.json'
import statusResultJson from '../../../../pkg/rpcproto/testdata/rpc/status_result.json'
import subscribeParamsJson from '../../../../pkg/rpcproto/testdata/rpc/subscribe_params.json'
import syncParamsJson from '../../../../pkg/rpcproto/testdata/rpc/sync_params.json'
import syncResultJson from '../../../../pkg/rpcproto/testdata/rpc/sync_result.json'
import trustCertParamsJson from '../../../../pkg/rpcproto/testdata/rpc/trust_cert_params.json'
import workspaceCreateParamsJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_create_params.json'
import workspaceCreateResultJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_create_result.json'
import workspaceFindParamsJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_find_params.json'
import workspaceIdParamsJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_id_params.json'
import workspaceInfoJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_info.json'
import workspaceInfoNewJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_info_new.json'
import workspaceRefreshParamsJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_refresh_params.json'
import workspaceRemoveParamsJson from '../../../../pkg/rpcproto/testdata/rpc/workspace_remove_params.json'
import workspacesResultJson from '../../../../pkg/rpcproto/testdata/rpc/workspaces_result.json'
import writtenPathResultJson from '../../../../pkg/rpcproto/testdata/rpc/written_path_result.json'
import type {
  AdoptPreviewResult,
  AgentErrorBody,
  AuthChangePasswordParams,
  AuthLoginParams,
  AuthLoginResult,
  AuthProbeResult,
  AuthServersResult,
  Branch,
  BranchesCreateParams,
  BranchesResult,
  BranchesSwitchParams,
  BusyDetails,
  CertChangedDetails,
  CertUntrustedDetails,
  ChangesResult,
  CommitParams,
  CommitResult,
  ConnectionEvent,
  DiagnosticsParams,
  DiscardPendingResult,
  Empty,
  Endpoint,
  ExportRevisionParams,
  Failure,
  FileStatus,
  HelloParams,
  HelloResult,
  HistoryCommitParams,
  HistoryCommitResult,
  HistoryListParams,
  HistoryListResult,
  IncomingResult,
  LocksAcquireParams,
  LocksListParams,
  LocksReleaseParams,
  LocksReleaseResult,
  LocksResult,
  Notification,
  OpCancelParams,
  OpFinishedEvent,
  OpsResult,
  PathsDetails,
  PendingCommitDetails,
  PathsParams,
  Progress,
  ReposBranchesParams,
  ReposResult,
  ResolveParams,
  ResolveResult,
  RevertParams,
  RevertResult,
  Revision,
  ServerCallParams,
  ServerCallResult,
  ServerEventData,
  ServerParams,
  Settings,
  SettingsPatch,
  StatusParams,
  StatusResult,
  SubscribeParams,
  SyncParams,
  SyncResult,
  TrustCertParams,
  WorkspaceChangedEvent,
  WorkspaceCreateParams,
  WorkspaceCreateResult,
  WorkspaceFindParams,
  WorkspaceIDParams,
  WorkspaceInfo,
  WorkspaceRefreshParams,
  WorkspaceRemoveParams,
  WorkspacesResult,
  WrittenPathResult,
} from './types'

// JSON imports have string where the types have a union of literals.
type Widen<T> = T extends string
  ? string
  : T extends (infer U)[]
    ? Widen<U>[]
    : T extends object
      ? { [K in keyof T]: Widen<T[K]> }
      : T

// A field that the type does not have becomes never, so that it cannot be assigned.
type NoExtra<J, T> = unknown extends T
  ? J
  : J extends (infer U)[]
    ? NoExtra<U, Extract<NonNullable<T>, unknown[]>[number]>[]
    : J extends object
      ? {
          [K in keyof J]: K extends keyof NonNullable<T> ? NoExtra<J[K], NonNullable<T>[K]> : never
        }
      : J

function golden<T>() {
  return <J extends Widen<T>>(json: J & NoExtra<J, T>): J => json
}

const checked: Record<string, unknown> = {
  adopt_preview_result: golden<AdoptPreviewResult>()(adoptPreviewResultJson),
  auth_change_password_params: golden<AuthChangePasswordParams>()(authChangePasswordParamsJson),
  auth_login_params: golden<AuthLoginParams>()(authLoginParamsJson),
  auth_login_result: golden<AuthLoginResult>()(authLoginResultJson),
  auth_probe_result: golden<AuthProbeResult>()(authProbeResultJson),
  auth_servers_result: golden<AuthServersResult>()(authServersResultJson),
  branch: golden<Branch>()(branchJson),
  branches_create_params: golden<BranchesCreateParams>()(branchesCreateParamsJson),
  branches_result: golden<BranchesResult>()(branchesResultJson),
  branches_switch_params: golden<BranchesSwitchParams>()(branchesSwitchParamsJson),
  busy_details: golden<BusyDetails>()(busyDetailsJson),
  cert_changed_details: golden<CertChangedDetails>()(certChangedDetailsJson),
  cert_untrusted_details: golden<CertUntrustedDetails>()(certUntrustedDetailsJson),
  changes_result: golden<ChangesResult>()(changesResultJson),
  commit_params: golden<CommitParams>()(commitParamsJson),
  commit_result: golden<CommitResult>()(commitResultJson),
  commit_result_nothing: golden<CommitResult>()(commitResultNothingJson),
  diagnostics_params: golden<DiagnosticsParams>()(diagnosticsParamsJson),
  discard_pending_result: golden<DiscardPendingResult>()(discardPendingResultJson),
  empty: golden<Empty>()(emptyJson),
  endpoint: golden<Endpoint>()(endpointJson),
  error: golden<AgentErrorBody>()(errorJson),
  error_codes: golden<string[]>()(errorCodesJson),
  event_connection: golden<ConnectionEvent>()(eventConnectionJson),
  event_notification: golden<Notification>()(eventNotificationJson),
  event_notification_server: golden<Notification>()(eventNotificationServerJson),
  event_op_finished: golden<OpFinishedEvent>()(eventOpFinishedJson),
  event_op_finished_failed: golden<OpFinishedEvent>()(eventOpFinishedFailedJson),
  event_server_event: golden<ServerEventData>()(eventServerEventJson),
  event_workspace_changed: golden<WorkspaceChangedEvent>()(eventWorkspaceChangedJson),
  event_workspace_changed_all: golden<WorkspaceChangedEvent>()(eventWorkspaceChangedAllJson),
  export_revision_params: golden<ExportRevisionParams>()(exportRevisionParamsJson),
  failure: golden<Failure>()(failureJson),
  file_status: golden<FileStatus>()(fileStatusJson),
  file_status_untracked: golden<FileStatus>()(fileStatusUntrackedJson),
  hello_params: golden<HelloParams>()(helloParamsJson),
  hello_result: golden<HelloResult>()(helloResultJson),
  history_commit_params: golden<HistoryCommitParams>()(historyCommitParamsJson),
  history_commit_result: golden<HistoryCommitResult>()(historyCommitResultJson),
  history_list_params: golden<HistoryListParams>()(historyListParamsJson),
  history_list_result: golden<HistoryListResult>()(historyListResultJson),
  incoming_result: golden<IncomingResult>()(incomingResultJson),
  locks_acquire_params: golden<LocksAcquireParams>()(locksAcquireParamsJson),
  locks_list_params: golden<LocksListParams>()(locksListParamsJson),
  locks_release_params: golden<LocksReleaseParams>()(locksReleaseParamsJson),
  locks_release_result: golden<LocksReleaseResult>()(locksReleaseResultJson),
  locks_result: golden<LocksResult>()(locksResultJson),
  op_cancel_params: golden<OpCancelParams>()(opCancelParamsJson),
  ops_result: golden<OpsResult>()(opsResultJson),
  paths_details: golden<PathsDetails>()(pathsDetailsJson),
  paths_params: golden<PathsParams>()(pathsParamsJson),
  pending_commit_details: golden<PendingCommitDetails>()(pendingCommitDetailsJson),
  progress: golden<Progress>()(progressJson),
  repos_branches_params: golden<ReposBranchesParams>()(reposBranchesParamsJson),
  repos_result: golden<ReposResult>()(reposResultJson),
  resolve_params: golden<ResolveParams>()(resolveParamsJson),
  resolve_result: golden<ResolveResult>()(resolveResultJson),
  revert_params: golden<RevertParams>()(revertParamsJson),
  revert_result: golden<RevertResult>()(revertResultJson),
  revision: golden<Revision>()(revisionJson),
  revision_moved: golden<Revision>()(revisionMovedJson),
  server_call_params: golden<ServerCallParams>()(serverCallParamsJson),
  server_call_result: golden<ServerCallResult>()(serverCallResultJson),
  server_params: golden<ServerParams>()(serverParamsJson),
  settings: golden<Settings>()(settingsJson),
  settings_patch: golden<SettingsPatch>()(settingsPatchJson),
  status_params: golden<StatusParams>()(statusParamsJson),
  status_result: golden<StatusResult>()(statusResultJson),
  subscribe_params: golden<SubscribeParams>()(subscribeParamsJson),
  sync_params: golden<SyncParams>()(syncParamsJson),
  sync_result: golden<SyncResult>()(syncResultJson),
  trust_cert_params: golden<TrustCertParams>()(trustCertParamsJson),
  workspace_create_params: golden<WorkspaceCreateParams>()(workspaceCreateParamsJson),
  workspace_create_result: golden<WorkspaceCreateResult>()(workspaceCreateResultJson),
  workspace_find_params: golden<WorkspaceFindParams>()(workspaceFindParamsJson),
  workspace_id_params: golden<WorkspaceIDParams>()(workspaceIdParamsJson),
  workspace_info: golden<WorkspaceInfo>()(workspaceInfoJson),
  workspace_info_new: golden<WorkspaceInfo>()(workspaceInfoNewJson),
  workspace_refresh_params: golden<WorkspaceRefreshParams>()(workspaceRefreshParamsJson),
  workspace_remove_params: golden<WorkspaceRemoveParams>()(workspaceRemoveParamsJson),
  workspaces_result: golden<WorkspacesResult>()(workspacesResultJson),
  written_path_result: golden<WrittenPathResult>()(writtenPathResultJson),
}

test('every golden file of the agent has a type', () => {
  const files = Object.keys(import.meta.glob('../../../../pkg/rpcproto/testdata/rpc/*.json')).map(
    (path) => path.slice(path.lastIndexOf('/') + 1, -'.json'.length),
  )
  expect(Object.keys(checked).sort()).toEqual(files.sort())
})

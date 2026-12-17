// The DTOs of the agent (04 §12) and of the server API that it passes through
// (03). The names of the fields are the contract: contract.test.ts checks every
// type against the golden JSON of pkg/rpcproto.

export type Role = 'reader' | 'writer' | 'maintainer' | 'admin'
export type ChangeAction = 'add' | 'modify' | 'delete'
export type LocalState =
  'unchanged' | 'modified' | 'added' | 'deleted' | 'absent' | 'excluded' | 'ignored' | 'conflicted'
export type RemoteState =
  'current' | 'outdated' | 'deleted_on_server' | 'new_on_server' | 'none' | 'unknown'
export type ConflictKind =
  'both_modified' | 'modified_vs_deleted' | 'deleted_vs_modified' | 'both_added'
export type Connection =
  'online' | 'offline' | 'auth_required' | 'cert_untrusted' | 'cert_changed' | 'no_access'
export type ScanState = 'idle' | 'scanning'
export type ProblemKind = 'invalid_path' | 'symlink'
export type WorkspaceMode = 'clone' | 'adopt'
export type Resolution = 'mine' | 'theirs'
export type ClientKind = 'desktop' | 'ue-plugin' | 'dev'

export type Empty = Record<string, never>

export interface AgentErrorBody {
  code: string
  message: string
  details: Record<string, unknown>
}

export interface Failure {
  path: string
  code: string
  message: string
}

// Server DTOs.

export interface UserShort {
  id: number
  login: string
  display_name: string
}

export interface User extends UserShort {
  email: string
  is_admin: boolean
  disabled: boolean
  must_change_password: boolean
  created_at: string
}

export interface ServerInfo {
  product: string
  version: string
  api_version: number
  min_client_version: string
  server_id: string
  server_name: string
  time: string
}

export interface RepoSettings {
  lockable_patterns: string[]
  text_patterns: string[]
  enforce_readonly: boolean
  max_file_size_mb: number
}

export interface RepoStats {
  commit_count: number
  storage_bytes: number
}

export interface Repo {
  id: number
  name: string
  description: string
  default_branch: string
  archived: boolean
  created_at: string
  my_role: Role
  settings: RepoSettings
  stats?: RepoStats
}

export interface Branch {
  name: string
  head_commit_id: number
  protected: boolean
  is_default: boolean
  created_at: string
  created_by: UserShort
}

export interface Change {
  path: string
  action: ChangeAction
  old_blob: string | null
  new_blob: string | null
  size: number
  moved_from: string | null
}

export interface Commit {
  id: number
  branch: string
  parents: number[]
  author: UserShort
  message: string
  created_at: string
  change_count: number
  workspace_id: string | null
  path_change?: Change
}

export interface Lock {
  path: string
  owner: UserShort
  workspace_id: string
  workspace_name: string
  host_name: string
  branch: string
  comment: string
  created_at: string
}

export interface ServerSideEvent {
  id: number
  type: string
  repo?: string
  at: string
  data: unknown
}

// Administration (03 §12).

export interface Member {
  user: UserShort
  role: Role
}

export type JobKind = 'gc' | 'fsck' | 'backup'
export type JobStatus = 'running' | 'succeeded' | 'failed'

export interface Job {
  id: number
  kind: JobKind
  status: JobStatus
  started_by: UserShort | null
  started_at: string
  finished_at: string | null
  result: Record<string, unknown>
}

export interface AdminRepoStatus {
  name: string
  commit_count: number
  storage_bytes: number
  locks: number
}

export interface AdminStatus {
  version: string
  uptime_sec: number
  data_dir: string
  db_size_bytes: number
  objects_bytes: number
  disk_free_bytes: number
  disk_total_bytes: number
  users: number
  repos: AdminRepoStatus[]
  jobs_running: Job[]
  backup_enabled: boolean
}

export interface AuditEntry {
  id: number
  user: UserShort | null
  action: string
  target: string
  details: Record<string, unknown>
  ip: string
  created_at: string
}

export interface AuditResponse {
  entries: AuditEntry[]
  next_before: number | null
}

// Status and changes.

export interface ConflictInfo {
  kind: ConflictKind
  server_blob: string | null
  server_commit: number | null
  base_blob: string | null
}

export interface FileLock {
  owner_login: string
  owner_name: string
  is_mine: boolean
  workspace_id: string
  host_name: string
  since: string
}

export interface FileStatus {
  path: string
  abs_path: string
  local: LocalState
  remote: RemoteState
  tracked: boolean
  lockable: boolean
  text: boolean
  lock: FileLock | null
  have_commit: number | null
  head_commit: number | null
  size: number
  readonly: boolean
  conflict: ConflictInfo | null
  ofpa?: { level: string }
}

export interface Revision {
  commit_id: number
  author_login: string
  author_name: string
  message: string
  created_at: string
  action: ChangeAction
  blob: string | null
  size: number
  moved_from: string | null
}

export interface StatusParams {
  workspace_id: string
  paths: string[]
  recursive?: boolean
  only_interesting: boolean
  include_history: boolean
  history_limit?: number
}

export interface StatusResult {
  files: FileStatus[]
  dirs?: { path: string; name: string }[]
  history?: Record<string, Revision[]>
}

export interface ChangesResult {
  changes: FileStatus[]
  excluded: FileStatus[]
  conflicts: FileStatus[]
}

export interface IncomingItem {
  path: string
  action: ChangeAction
  size: number
  commit_id: number
  conflict: boolean
}

export interface IncomingResult {
  head_commit: number | null
  items: IncomingItem[]
}

export interface SyncParams {
  workspace_id: string
  paths?: string[]
  to_commit?: number
  op_id: string
}

export interface SyncResult {
  downloaded: number
  deleted: number
  bytes: number
  conflicts: string[]
  failed: Failure[]
  head_commit: number | null
  up_to_date: boolean
}

export interface CommitParams {
  workspace_id: string
  paths: string[]
  message: string
  keep_locks?: string[]
  op_id: string
}

export interface CommitResult {
  commit: Commit | null
  released_locks: string[]
  uploaded_bytes: number
  dedup_bytes: number
}

/** The result of commit.discard_pending (04 §6.6). */
export interface DiscardPendingResult {
  discarded: boolean
}

// Locks.

export interface LocksListParams {
  workspace_id: string
  mine_only?: boolean
  prefix?: string
}

export interface LocksAcquireParams {
  workspace_id: string
  paths: string[]
  comment?: string
}

export interface LocksReleaseParams {
  workspace_id: string
  paths: string[]
  allow_modified: boolean
  force_others: boolean
}

export interface LocksResult {
  locks: Lock[]
}

export interface LocksReleaseResult {
  released: string[]
  not_owned: string[]
}

// Reverting, conflicts, history, branches.

export interface RevertParams {
  workspace_id: string
  paths: string[]
  delete_added: boolean
  release_locks?: boolean
  op_id: string
}

export interface RevertResult {
  reverted: string[]
  failed: Failure[]
}

export interface PathsParams {
  workspace_id: string
  paths: string[]
}

export interface ResolveParams {
  workspace_id: string
  paths: string[]
  resolution: Resolution
  op_id: string
}

export interface ResolveResult {
  resolved: string[]
  failed: Failure[]
}

export interface HistoryListParams {
  workspace_id: string
  path?: string
  branch?: string
  before?: number
  limit?: number
}

export interface HistoryListResult {
  commits: Commit[]
  next_before: number | null
  have_commit?: number
}

export interface HistoryCommitParams {
  workspace_id: string
  commit_id: number
  offset?: number
  limit?: number
}

export interface HistoryCommitResult {
  commit: Commit
  changes: Change[]
  total: number
}

export interface ExportRevisionParams {
  workspace_id: string
  path: string
  commit_id: number
  dest_path?: string
  op_id: string
}

export interface BranchesResult {
  branches: Branch[]
  current?: string
}

export interface BranchesCreateParams {
  workspace_id: string
  name: string
  from_commit_id?: number
  switch: boolean
}

export interface BranchesSwitchParams {
  workspace_id: string
  name: string
  op_id: string
}

// Workspaces.

export interface WorkspaceInfo {
  id: string
  name: string
  root_path: string
  server_url: string
  repo: string
  branch: string
  user_login: string
  head_commit: number | null
  incoming_count: number
  change_count: number
  conflict_count: number
  excluded_count: number
  my_locks_count: number
  connection: Connection
  scan_state: ScanState
  last_scan_at: string | null
  enforce_readonly: boolean
  lockable_patterns: string[]
  problems: { path: string; kind: ProblemKind; message: string }[]
  busy_op: { op_id: string; kind: string } | null
}

export interface WorkspacesResult {
  workspaces: WorkspaceInfo[]
}

export interface WorkspaceCreateParams {
  server_url: string
  repo: string
  branch: string
  root_path: string
  name: string
  mode: WorkspaceMode
  op_id: string
}

export interface WorkspaceCreateResult extends WorkspaceInfo {
  warnings?: string[]
}

export interface AdoptPreviewResult {
  matching: number
  differing: number
  local_only: number
  server_only: number
  upload_bytes_estimate: number
}

export interface WorkspaceFindParams {
  path: string
}

export interface WorkspaceIDParams {
  workspace_id: string
}

export interface WorkspaceRefreshParams {
  workspace_id: string
  paths?: string[]
  /** Every file is hashed again, whatever its size and mtime (04 §4.1). */
  rehash?: boolean
  op_id: string
}

export interface WorkspaceRemoveParams {
  workspace_id: string
  delete_files: boolean
}

// Agent, servers and authentication.

export interface HelloParams {
  client: ClientKind
  client_version: string
}

export interface HelloResult {
  agent_version: string
  protocol: number
  pid: number
}

export interface Settings {
  autostart: boolean
  transfer_parallelism: number
  bandwidth_limit_mbps: number
  full_rescan_minutes: number
  notifications: boolean
}

export type SettingsPatch = Partial<Settings>

export interface DiagnosticsParams {
  dest_path: string
}

export interface WrittenPathResult {
  written_path: string
}

export interface Endpoint {
  pipe: string
  pid: number
  version: string
  protocol: number
  started_at: string
}

export interface BusyDetails {
  op_id: string
  kind: string
}

export interface PathsDetails {
  paths: string[]
}

/** The details of PENDING_COMMIT: the commit that the server has not confirmed (04 §6.6). */
export interface PendingCommitDetails {
  message: string
  paths: string[]
  reason: string
}

export interface CertUntrustedDetails {
  fingerprint: string
  subject: string
  not_after: string
}

export interface CertChangedDetails {
  expected: string
  actual: string
}

export interface ServerParams {
  server_url: string
}

export interface AuthServer {
  url: string
  name: string
  server_id: string
  login: string
  user: User | null
  state: Connection
}

export interface AuthServersResult {
  servers: AuthServer[]
}

export interface CertInfo {
  fingerprint: string
  subject: string
  not_after: string
  trusted: boolean
  pinned_fingerprint?: string
}

export interface AuthProbeResult {
  server_info: ServerInfo
  cert: CertInfo
}

export interface TrustCertParams {
  server_url: string
  fingerprint: string
}

export interface AuthLoginParams {
  server_url: string
  login: string
  password: string
}

export interface AuthLoginResult {
  user: User
}

export interface AuthChangePasswordParams {
  server_url: string
  old_password: string
  new_password: string
}

export interface ServerCallParams {
  server_url: string
  method: string
  path: string
  query?: Record<string, string>
  body?: unknown
}

export interface ServerCallResult {
  status: number
  body: unknown
}

export interface ReposResult {
  repos: Repo[]
}

export interface ReposBranchesParams {
  server_url: string
  repo: string
}

// Operations and events (04 §11.3, §11.4).

export interface Progress {
  op_id: string
  stage: string
  message: string
  files_done: number
  files_total: number
  bytes_done: number
  bytes_total: number
}

export interface OpCancelParams {
  op_id: string
}

export interface OpsResult {
  ops: {
    op_id: string
    kind: string
    workspace_id: string
    started_at: string
    progress: Progress | null
  }[]
}

export interface SubscribeParams {
  workspace_ids?: string[]
}

export interface WorkspaceChangedEvent {
  workspace_id: string
  paths: string[] | null
  reason: string
}

export interface ConnectionEvent {
  server_url: string
  state: Connection
}

export interface OpFinishedEvent {
  op_id: string
  kind: string
  workspace_id: string
  ok: boolean
  error?: AgentErrorBody
}

export interface ServerEventData {
  server_url: string
  event: ServerSideEvent
}

export interface Notification {
  kind: string
  title: string
  text: string
  workspace_id?: string
}

/** The query keys of 05 §1.2. */
export const keys = {
  certProbe: (url: string) => ['certProbe', url] as const,
  repos: (url: string) => ['repos', url] as const,
  repoBranches: (url: string, repo: string) => ['repos', url, repo, 'branches'] as const,
  servers: ['servers'] as const,
  agentSettings: ['agentSettings'] as const,
  appInfo: ['appInfo'] as const,
  engines: ['engines'] as const,
  serverInfo: (url: string) => ['serverInfo', url] as const,
  // Everything of the administration of one server is under ['admin', url].
  admin: (url: string, ...what: string[]) => ['admin', url, ...what] as const,
  workspaces: ['workspaces'] as const,
  wsInfo: (id: string) => ['wsInfo', id] as const,
  changes: (id: string) => ['changes', id] as const,
  incoming: (id: string) => ['incoming', id] as const,
  status: (id: string, dir?: string) =>
    dir === undefined ? (['status', id] as const) : (['status', id, dir] as const),
  locks: (id: string) => ['locks', id] as const,
  history: (id: string, path?: string) =>
    path === undefined ? (['history', id] as const) : (['history', id, path] as const),
  commit: (id: string, commitId: number) => ['commit', id, commitId] as const,
  branches: (id: string) => ['branches', id] as const,
}

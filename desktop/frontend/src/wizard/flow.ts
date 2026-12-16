// The rules of the wizard of a working copy (05 §4), free of the UI.
import type { AdoptPreviewResult, AuthServer, Repo, WorkspaceInfo } from '../api/types'

/** A server the wizard can work with: logged in and with a password of its own. */
export function isUsable(server: AuthServer): boolean {
  if (!server.user || server.user.must_change_password) return false
  return server.state !== 'auth_required' && !server.state.startsWith('cert_')
}

export function filterRepos(repos: readonly Repo[], search: string): Repo[] {
  const needle = search.trim().toLowerCase()
  return repos.filter((r) => `${r.name}\n${r.description}`.toLowerCase().includes(needle))
}

/** A branch without files: the first commit of an adopted folder fills it. */
export function isEmptyBranch(preview: AdoptPreviewResult): boolean {
  return preview.matching + preview.differing + preview.server_only === 0
}

/** The working copy of a folder, as after a clone that was canceled half way. */
export function copyAt(
  list: readonly WorkspaceInfo[],
  rootPath: string,
): WorkspaceInfo | undefined {
  const norm = (p: string) => p.replace(/\//g, '\\').replace(/\\+$/, '').toLowerCase()
  return list.find((w) => norm(w.root_path) === norm(rootPath))
}

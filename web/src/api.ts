export type Identity = { username?: string; role: string; namespace: string; module_registry_host?: string };
export type ModuleVersion = { version: string; description: string; created_at?: string };
export type Module = { namespace: string; name: string; provider: string; repository: string; versions: ModuleVersion[]; downloads: number };
export type DownloadStats = { week: number; month: number; year: number; total: number };
export type Tag = { name: string; version: string; enabled: boolean; moved: boolean; missing: boolean };

export function moduleHash(module: Module) {
  return `#modules/${[module.namespace, module.name, module.provider].map(encodeURIComponent).join("/")}`;
}

export function modulePath(module: Module) {
  return `/api/v1/modules/${[module.namespace, module.name, module.provider].map(encodeURIComponent).join("/")}`;
}

export class ApiError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

export async function request<T>(path: string, options: RequestInit = {}): Promise<T> {
  const headers = new Headers(options.headers);
  if (options.body && !(options.body instanceof FormData)) headers.set("Content-Type", "application/json");
  const response = await fetch(path, { ...options, headers, cache: "no-store", credentials: "same-origin" });
  if (!response.ok) {
    const body = await response.json().catch(() => ({})) as { error?: string };
    throw new ApiError(body.error || "The request could not be completed.", response.status);
  }
  return response.json() as Promise<T>;
}

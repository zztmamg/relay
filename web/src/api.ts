export class ApiError extends Error {
  status: number;

  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const method = (init?.method || "GET").toUpperCase();
  const csrf = document.cookie
    .split(";")
    .map((part) => part.trim())
    .find((part) => part.startsWith("relay_csrf="))
    ?.slice("relay_csrf=".length);
  const response = await fetch(path, {
    credentials: "include",
    ...init,
    headers: {
      Accept: "application/json",
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...(method !== "GET" && method !== "HEAD" && csrf
        ? { "X-Relay-CSRF": decodeURIComponent(csrf) }
        : {}),
      ...(init?.headers ?? {}),
    },
  });
  const raw = await response.text();
  let body: unknown = null;
  if (raw) {
    try {
      body = JSON.parse(raw);
    } catch {
      if (response.ok) throw new ApiError("服务返回了无效的数据，请刷新后重试", response.status);
      body = raw;
    }
  }
  if (!response.ok) {
    const message =
      typeof body === "object" &&
      body !== null &&
      "error" in body &&
      typeof body.error === "string"
        ? body.error
        : typeof body === "object" &&
            body !== null &&
            "message" in body &&
            typeof body.message === "string"
          ? body.message
          : response.status === 401
            ? "登录凭证无效或已过期"
            : `请求失败（${response.status}）`;
    throw new ApiError(message, response.status);
  }
  return body as T;
}

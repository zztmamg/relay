import { createContext, useContext, useEffect, useMemo, useSyncExternalStore, type ReactNode } from "react";
import { request } from "./api";
import { LiveClient, resourceTopics, type Loader, type Snapshot } from "./live";

const Context = createContext<LiveClient | null>(null);
const empty: Snapshot<never> = { error: "", loading: false };
const noop = () => () => {};
export function LiveUpdates({ onState, onConnection, revision, children }: {
  onState: () => void; onConnection: (live: boolean) => void; revision: number; children: ReactNode;
}) {
  const client = useMemo(() => new LiveClient(onState, onConnection, revision), [onState, onConnection]);
  useEffect(() => client.start(), [client]);
  return <Context.Provider value={client}>{children}</Context.Provider>;
}

export function useLiveResource<T>(url: string | undefined, loader?: Loader<T>, fallback = true, topics: string[] = []) {
  const client = useContext(Context);
  if (!client) throw new Error("LiveUpdates provider is required");
  const resource = url ? client.resource<T>(url, loader || ((signal) => request<T>(url, { signal })), fallback, [...resourceTopics(url), ...topics]) : undefined;
  const snapshot = useSyncExternalStore(resource?.subscribe || noop, resource?.getSnapshot || (() => empty));
  return { ...snapshot, refresh: resource?.refresh || (() => {}), replace: resource?.replace || (() => {}) };
}

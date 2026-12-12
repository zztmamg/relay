import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useResource } from "./product";

export type Person = { id: string; username?: string; name: string; role: "owner" | "member"; disabled?: boolean };
type People = { list: Person[]; name: (id?: string) => string };

const fallback: People = { list: [], name: id => id || "未记录" };
const PeopleContext = createContext<People>(fallback);

// People are shown by their display name everywhere. An ID that has no
// account (for example an identity from before accounts existed) is shown as
// it is rather than hidden.
export function PeopleProvider({ children }: { children: ReactNode }) {
  const accounts = useResource<{ accounts: Person[] }>("/api/accounts", 0, ["accounts"]);
  const value = useMemo<People>(() => {
    const list = accounts.data?.accounts ?? [];
    const names = new Map(list.map(person => [person.id, person.name]));
    // The owner who signs in with the recovery token has no account row yet.
    return { list, name: id => (id && names.get(id)) || (id === "owner" ? "所有者" : id) || "未记录" };
  }, [accounts.data]);
  return <PeopleContext.Provider value={value}>{children}</PeopleContext.Provider>;
}

export const usePeople = () => useContext(PeopleContext);

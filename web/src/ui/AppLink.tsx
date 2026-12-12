import type { AnchorHTMLAttributes } from "react";

/** Keep real links for new tabs; ordinary clicks use App's existing route listener. */
export function AppLink({ href, onClick, ...props }: AnchorHTMLAttributes<HTMLAnchorElement> & { href: string }) {
  const url = new URL(href, location.href);
  const workspace = new URLSearchParams(location.search).get("workspace");
  if (url.origin === location.origin && workspace && !url.searchParams.has("workspace")) url.searchParams.set("workspace", workspace);
  return <a {...props} href={url.origin === location.origin ? `${url.pathname}${url.search}${url.hash}` : url.href} onClick={event => {
    onClick?.(event);
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || props.download !== undefined || props.target && props.target !== "_self" || url.origin !== location.origin) return;
    event.preventDefault();
    if (`${url.pathname}${url.search}${url.hash}` !== `${location.pathname}${location.search}${location.hash}`) history.pushState(null, "", url);
    window.dispatchEvent(new PopStateEvent("popstate"));
  }} />;
}

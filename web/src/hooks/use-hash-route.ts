import { useCallback, useEffect, useState } from "react";

// The app keeps where the user is in the URL hash (#/settings/network), not in
// the path: /settings, /torrents and /{hash}/{idx} are compatibility routes of
// the server (TorrServer, Stremio) and must never be taken by the UI.

const parse = (hash: string): string[] =>
  hash.replace(/^#\/?/, "").split("/").filter(Boolean).map(decodeURIComponent);

// useHashRoute returns the route segments and a navigate function. Navigation
// adds a history entry, so back and forward move between views.
export function useHashRoute(): [string[], (...segments: string[]) => void] {
  const [route, setRoute] = useState(() => parse(window.location.hash));

  useEffect(() => {
    const onChange = () => setRoute(parse(window.location.hash));
    window.addEventListener("hashchange", onChange);
    return () => window.removeEventListener("hashchange", onChange);
  }, []);

  const navigate = useCallback((...segments: string[]) => {
    const next = "#/" + segments.map(encodeURIComponent).join("/");
    if (window.location.hash !== next) window.location.hash = next;
  }, []);

  return [route, navigate];
}

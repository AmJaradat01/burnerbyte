"use client";

import { usePathname } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import { ROUTE_LOADING_ATTR } from "@/components/skeletons/page-skeletons";

/**
 * A short bar at the top of the window after each navigation, for pages
 * that appear at once (from the router cache). When the new page shows a
 * loading placeholder instead, that placeholder is the one loader on
 * screen and the bar stays hidden. The bar is decorative: the placeholder
 * announces loading to assistive technology.
 */
export function PageProgress() {
  const pathname = usePathname();
  const [progress, setProgress] = useState(0);
  const [visible, setVisible] = useState(false);
  const timeoutRef = useRef<ReturnType<typeof setTimeout>>(null);

  useEffect(() => {
    // Synchronous setState is intentional: the bar reacts in the same frame
    // as the route change.
    if (document.querySelector(`[${ROUTE_LOADING_ATTR}]`)) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setVisible(false);
      setProgress(0);
      return;
    }
    setVisible(true);
    setProgress(30);

    const mid = setTimeout(() => setProgress(70), 100);
    const end = setTimeout(() => setProgress(100), 300);
    const hide = setTimeout(() => {
      setVisible(false);
      setProgress(0);
    }, 500);

    timeoutRef.current = hide;

    return () => {
      clearTimeout(mid);
      clearTimeout(end);
      clearTimeout(hide);
    };
  }, [pathname]);

  if (!visible && progress === 0) return null;

  return (
    <div className="fixed top-0 left-0 right-0 z-[110] h-0.5 bg-primary/20" aria-hidden="true">
      <div
        className="h-full bg-primary transition-all duration-300 ease-out"
        style={{ width: `${progress}%`, opacity: visible ? 1 : 0 }}
      />
    </div>
  );
}

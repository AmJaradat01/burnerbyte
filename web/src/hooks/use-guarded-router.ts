"use client";

import { useMemo } from "react";
import { useRouter } from "next/navigation";
import { guardNavigation, type GuardOptions } from "@/lib/navigation-guard";

type AppRouter = ReturnType<typeof useRouter>;
type NavigateOptions = Parameters<AppRouter["push"]>[1];

export interface GuardedRouter {
  push: (href: string, options?: NavigateOptions & GuardOptions) => void;
  replace: (href: string, options?: NavigateOptions & GuardOptions) => void;
  back: (options?: GuardOptions) => void;
  forward: (options?: GuardOptions) => void;
  refresh: AppRouter["refresh"];
  prefetch: AppRouter["prefetch"];
}

function split<T extends object>(options: (T & GuardOptions) | undefined): [T | undefined, GuardOptions] {
  if (!options) return [undefined, {}];
  const { discard, ...rest } = options;
  return [Object.keys(rest).length > 0 ? (rest as T) : undefined, { discard }];
}

/**
 * The app router, with every navigation going through the unsaved-changes
 * guard of the page being left. Use it for navigation that starts in code
 * (menus, dialogs, buttons) rather than from a link; link clicks are guarded
 * by the page itself.
 */
export function useGuardedRouter(): GuardedRouter {
  const router = useRouter();
  return useMemo(() => ({
    push: (href, options) => {
      const [nav, guard] = split(options);
      guardNavigation(() => (nav ? router.push(href, nav) : router.push(href)), guard);
    },
    replace: (href, options) => {
      const [nav, guard] = split(options);
      guardNavigation(() => (nav ? router.replace(href, nav) : router.replace(href)), guard);
    },
    back: (options) => guardNavigation(() => router.back(), options ?? {}),
    forward: (options) => guardNavigation(() => router.forward(), options ?? {}),
    refresh: router.refresh,
    prefetch: router.prefetch,
  }), [router]);
}

/** Runs any other leaving action (switching organization, say) through the guard. */
export { guardNavigation };

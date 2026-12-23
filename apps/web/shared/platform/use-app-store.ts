"use client";

import * as React from "react";

import { resolveAppStore } from "./runtime";

const subscribeNothing = () => () => {};
const getServerAppStore = () => null;

/**
 * The app store that sells plans in this build (see resolveAppStore), read
 * after hydration so the static export's prerendered HTML (always null) and
 * the first client render agree.
 */
export function useAppStore(): "apple" | "google" | null {
  return React.useSyncExternalStore(subscribeNothing, resolveAppStore, getServerAppStore);
}

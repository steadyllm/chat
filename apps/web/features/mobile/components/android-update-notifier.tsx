"use client";

import { useMobileAndroidUpdate } from "@/features/mobile/hooks/use-mobile-android-update";

/** Self-hosted Android APK only: offers and installs new releases (see useMobileAndroidUpdate). */
export function AndroidUpdateNotifier(): null {
  useMobileAndroidUpdate();
  return null;
}

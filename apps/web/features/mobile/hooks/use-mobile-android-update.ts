"use client";

import { useTranslations } from "next-intl";
import * as React from "react";
import { toast } from "sonner";

import { useLocalizedErrorMessage } from "@/i18n/use-localized-error";
import { resolveConfiguredApiBaseURL } from "@/shared/api/http-client";
import { isRecord, isString } from "@/shared/lib/type-guards";
import {
  type AndroidRelease,
  checkAndroidUpdate,
  downloadAndroidUpdate,
  installAndroidUpdate,
  isAndroidDirectBuild,
  onAndroidAppResume,
} from "@/shared/platform/android-updater";

// Self-hosted Android APK only: checks <server>/android/latest.json on launch,
// whenever the app comes back to the foreground (at most every few hours) and
// offers the update in a toast. Nothing is downloaded until the user taps
// "update"; the APK is then downloaded and verified inside the app and handed to
// the system installer, which asks the user to confirm.

const CHECK_INTERVAL_MS = 4 * 60 * 60 * 1000;
const TOAST_ID = "android-update";

/** Runs the update checks; renders nothing itself (see AndroidUpdateNotifier). */
export function useMobileAndroidUpdate(): void {
  const t = useTranslations("androidUpdate");
  const tRef = React.useRef(t);
  tRef.current = t;
  const resolveErrorMessage = useLocalizedErrorMessage();
  const resolveErrorMessageRef = React.useRef(resolveErrorMessage);
  resolveErrorMessageRef.current = resolveErrorMessage;

  React.useEffect(() => {
    if (!isAndroidDirectBuild()) {
      return;
    }
    let disposed = false;
    let lastCheck = 0;
    let busy = false;
    // Version already offered or being installed; not offered again this session.
    let offered = 0;
    let downloaded = 0;

    // The failure stays on screen, with the retry on the same toast.
    const fail = (error: unknown, release: AndroidRelease) => {
      const reason = isRecord(error) && isString(error.message) ? error.message : undefined;
      toast.error(tRef.current("failed", { message: resolveErrorMessageRef.current(error, reason) }), {
        id: TOAST_ID,
        duration: Infinity,
        action: { label: tRef.current("retry"), onClick: () => void update(release) },
      });
    };

    const offer = (release: AndroidRelease) => {
      toast.info(tRef.current("available", { version: release.versionName }), {
        id: TOAST_ID,
        description: release.notes || undefined,
        duration: Infinity,
        action: { label: tRef.current("update"), onClick: () => void update(release) },
      });
    };

    const update = async (release: AndroidRelease) => {
      if (busy) return;
      busy = true;
      try {
        if (downloaded !== release.versionCode) {
          toast.loading(tRef.current("downloading", { percent: 0 }), { id: TOAST_ID, duration: Infinity });
          await downloadAndroidUpdate(release, (percent) => {
            toast.loading(tRef.current("downloading", { percent }), { id: TOAST_ID, duration: Infinity });
          });
          downloaded = release.versionCode;
        }
        const outcome = await installAndroidUpdate();
        if (outcome === "permission") {
          // Android opened "Install unknown apps" for this app; installing needs a second tap.
          toast.info(tRef.current("allowInstall"), {
            id: TOAST_ID,
            duration: Infinity,
            action: { label: tRef.current("install"), onClick: () => void update(release) },
          });
          return;
        }
        // The system installer is open. If the user backs out, offer it again.
        toast.info(tRef.current("installerOpened", { version: release.versionName }), {
          id: TOAST_ID,
          duration: Infinity,
          action: { label: tRef.current("install"), onClick: () => void update(release) },
        });
      } catch (error) {
        downloaded = 0;
        fail(error, release);
      } finally {
        busy = false;
      }
    };

    const check = async () => {
      if (disposed || busy || Date.now() - lastCheck < CHECK_INTERVAL_MS) return;
      lastCheck = Date.now();
      let release: AndroidRelease | null;
      try {
        release = await checkAndroidUpdate(resolveConfiguredApiBaseURL());
      } catch {
        // Offline or no release published yet: stay silent, try again later.
        lastCheck = 0;
        return;
      }
      if (disposed || !release || release.versionCode === offered) return;
      offered = release.versionCode;
      offer(release);
    };

    void check();
    const stopResume = onAndroidAppResume(() => void check());
    return () => {
      disposed = true;
      stopResume();
    };
  }, []);
}

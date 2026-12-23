"use client";

import { useTranslations } from "next-intl";

import { Badge } from "@/components/ui/badge";
import { DesktopDistributionDetails } from "@/features/desktop/components/desktop-distribution-details";
import { useDesktopDistribution } from "@/features/desktop/hooks/use-desktop-distribution";
import packageMeta from "@/package.json";
import {
  SettingsFieldRow,
  SettingsSection,
  SettingsSectionSeparator,
} from "@/shared/components/settings-layout";

// "Desktop app" block at the bottom of Settings > General: the app version and
// how this copy was distributed (the fork has no About page to carry it).
// Renders nothing in a browser or when the shell could not report its
// distribution, separator included, so the General page looks unchanged there.

export function DesktopAppSettingsSection() {
  const t = useTranslations("desktopUpdate.settingsSection");
  const { status } = useDesktopDistribution();

  if (status !== "ready") {
    return null;
  }

  return (
    <>
      <SettingsSectionSeparator />
      <SettingsSection title={t("title")}>
        <SettingsFieldRow title={t("version")}>
          <Badge variant="secondary">v{packageMeta.version}</Badge>
        </SettingsFieldRow>
        {/* Block-level lines, so they sit below the row rather than inside its <p> description. */}
        <DesktopDistributionDetails />
      </SettingsSection>
    </>
  );
}

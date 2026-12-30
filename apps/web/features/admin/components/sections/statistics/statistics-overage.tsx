"use client";

import { CircleSlash, Hash, Maximize2, Wallet } from "lucide-react";
import { useLocale, useTranslations } from "next-intl";

import { Table, TableBody, TableCell, TableEmptyRow, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { BillingDisplayOptions } from "@/entities/billing";
import type { AdminUsageStatisticsData } from "@/features/admin/api";
import { resolveUserDisplayName } from "@/features/admin/model/log-display";
import { formatUsageBalance, formatUsageCost } from "@/features/admin/model/usage-log-billing";
import { formatStatisticsCount } from "./statistics-charts";
import { MetricCard } from "./statistics-metric-card";

export function AdminOverageStatisticsSection({
  overage,
  billingDisplay,
  loading,
}: {
  overage: AdminUsageStatisticsData["overage"] | null;
  billingDisplay: BillingDisplayOptions;
  loading: boolean;
}) {
  const t = useTranslations("adminStatistics.overage");
  const locale = useLocale();
  const cost = (value: number | undefined) => formatUsageCost(value ?? 0, billingDisplay);
  const users = overage?.users ?? [];

  return (
    <section className="space-y-6 px-1">
      <div className="space-y-1">
        <h3 className="text-sm font-semibold">{t("title")}</h3>
        <p className="text-xs text-muted-foreground">{t("description")}</p>
      </div>
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        <MetricCard label={t("metrics.calls")} value={formatStatisticsCount(overage?.callCount ?? 0, locale)} icon={<Hash className="size-4" />} loading={loading} />
        <MetricCard label={t("metrics.max")} value={cost(overage?.maxUSD)} icon={<Maximize2 className="size-4" />} loading={loading} />
        <MetricCard label={t("metrics.overdraft")} value={cost(overage?.overdraftUSD)} icon={<Wallet className="size-4" />} loading={loading} />
        <MetricCard label={t("metrics.uncollected")} value={cost(overage?.uncollectedUSD)} icon={<CircleSlash className="size-4" />} loading={loading} />
      </div>
      {loading ? null : (
        <>
          <p className="text-xs text-muted-foreground">
            {t("negativeBalances", { count: overage?.negativeBalanceUsers ?? 0, amount: cost(overage?.negativeBalanceUSD) })}
          </p>
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead>{t("columns.user")}</TableHead>
                <TableHead>{t("metrics.calls")}</TableHead>
                <TableHead>{t("metrics.max")}</TableHead>
                <TableHead>{t("metrics.overdraft")}</TableHead>
                <TableHead>{t("metrics.uncollected")}</TableHead>
                <TableHead>{t("columns.balance")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {users.map((user) => (
                <TableRow key={user.userID}>
                  <TableCell>
                    <span className="block max-w-[14rem] truncate" title={`${resolveUserDisplayName(user.userLabel, user.username, user.userID)} (#${user.userID})`}>
                      {resolveUserDisplayName(user.userLabel, user.username, user.userID)}
                    </span>
                  </TableCell>
                  <TableCell className="tabular-nums">{formatStatisticsCount(user.callCount, locale)}</TableCell>
                  <TableCell className="tabular-nums">{cost(user.maxUSD)}</TableCell>
                  <TableCell className="tabular-nums">{cost(user.overdraftUSD)}</TableCell>
                  <TableCell className="tabular-nums">{cost(user.uncollectedUSD)}</TableCell>
                  <TableCell className="tabular-nums">{formatUsageBalance(user.balanceUSD, billingDisplay)}</TableCell>
                </TableRow>
              ))}
              {users.length === 0 ? <TableEmptyRow colSpan={6}>{t("empty")}</TableEmptyRow> : null}
            </TableBody>
          </Table>
        </>
      )}
    </section>
  );
}

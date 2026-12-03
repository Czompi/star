<script lang="ts">
    import { goto } from "$app/navigation";
    import { resolve } from "$app/paths";
    import { describeSchedule, formatBytes } from "@/backups";
    import Button from "@/components/button.svelte";
    import Card from "@/components/card.svelte";
    import Icon from "@/components/icon.svelte";
    import Notice from "@/components/notice.svelte";
    import PageHeader from "@/components/page-header.svelte";
    import { hasPermission } from "@/index";
    import * as star from "@/star";
    import { tooltip } from "@/tooltip";
    import { formatTime, relativeTime } from "@/utils";
    import { onMount } from "svelte";
    import { toast } from "svelte-sonner";
    import HistoryChart from "../components/history-chart.svelte";

    const canWrite = hasPermission("admin:backup:write");

    let overview = $state<star.BackupOverview | null>(null);
    let starting = $state(false);

    const load = async () => {
        const result = await star.getBackupOverview();
        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        overview = result;
    };

    onMount(() => {
        load();

        const interval = setInterval(() => {
            if (overview?.running) load();
        }, 3000);

        return () => clearInterval(interval);
    });

    const startBackup = async () => {
        starting = true;
        const result = await star.createBackup();
        starting = false;

        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        toast.success("Started a backup");
        await load();
    };

    const latestFailure = $derived(
        overview?.recent.find((job) => job.status === "failed") ?? null,
    );

    const stale = $derived.by(() => {
        if (!overview || overview.schedule_hours <= 0) return false;

        const last = overview.stats.last_success_at;
        if (!last) return false;

        return Date.now() - Date.parse(last) > overview.schedule_hours * 2 * 3_600_000;
    });

    const successRate = $derived.by(() => {
        if (!overview) return null;

        const total = overview.stats.total_succeeded + overview.stats.total_failed;
        if (total === 0) return null;

        return Math.round((overview.stats.total_succeeded / total) * 100);
    });

    const nextRun = $derived.by(() => {
        if (!overview) return "-";
        if (overview.running) return "Running now";
        if (!overview.next_run_at) return overview.schedule_hours > 0 ? "Paused" : "Manual only";

        const next = Date.parse(overview.next_run_at);
        if (next <= Date.now()) return "Due now";

        return `in ${relativeTime(overview.next_run_at)}`;
    });
</script>

<PageHeader
    title="Backup Overview"
    description="Whether backups are running on schedule, how much they store and when they last failed"
>
    {#snippet actions()}
        {#if canWrite && overview?.configured && overview.encrypted}
            <Button
                loading={starting}
                disabled={starting || overview.running}
                onclick={startBackup}
            >
                <Icon icon="database-export" />
                Back up now
            </Button>
        {/if}
    {/snippet}
</PageHeader>

{#if overview}
    {#if !overview.configured}
        <Notice icon="cloud-off" title="Backups are not configured.">
            Choose where backups are stored before Star can create any.

            {#snippet actions()}
                <Button
                    variant="secondary"
                    onclick={() => goto(resolve("/admin/backups/settings"))}
                >
                    Configure
                </Button>
            {/snippet}
        </Notice>
    {:else if !overview.encrypted}
        <Notice icon="lock-open" title="No backup passphrase is set.">
            Backups are always encrypted, set a passphrase so Star can create
            them.

            {#snippet actions()}
                <Button
                    variant="secondary"
                    onclick={() => goto(resolve("/admin/backups/settings"))}
                >
                    Set passphrase
                </Button>
            {/snippet}
        </Notice>
    {:else if overview.stats.failure_streak > 0}
        <Notice
            tone="danger"
            icon="alert-octagon"
            title={overview.stats.failure_streak === 1
                ? "The last backup failed."
                : `The last ${overview.stats.failure_streak} backups failed.`}
        >
            {latestFailure?.error_message ?? "Check the backup jobs for details."}

            {#snippet actions()}
                <Button
                    variant="secondary"
                    onclick={() => goto(resolve("/admin/backups/jobs"))}
                >
                    View jobs
                </Button>
            {/snippet}
        </Notice>
    {:else if stale}
        <Notice icon="clock-exclamation" title="Backups are overdue.">
            The last successful backup is older than twice the schedule.
        </Notice>
    {/if}

    <div
        class="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-background-200 bg-background-200 lg:grid-cols-4"
    >
        <div class="flex flex-col gap-1 bg-background-100 p-4">
            <span class="text-xs text-muted select-none">Last successful</span>
            {#if overview.stats.last_success_at}
                <span
                    class="text-lg font-semibold"
                    {@attach tooltip(formatTime(new Date(overview.stats.last_success_at)))}
                >
                    {relativeTime(overview.stats.last_success_at)} ago
                </span>
            {:else}
                <span class="text-lg font-semibold text-muted">Never</span>
            {/if}
        </div>
        <div class="flex flex-col gap-1 bg-background-100 p-4">
            <span class="text-xs text-muted select-none">Next backup</span>
            <span
                class="text-lg font-semibold"
                {@attach tooltip(
                    overview.next_run_at ? formatTime(new Date(overview.next_run_at)) : null,
                )}
            >
                {nextRun}
            </span>
        </div>
        <div class="flex flex-col gap-1 bg-background-100 p-4">
            <span class="text-xs text-muted select-none">Stored</span>
            <span class="text-lg font-semibold">
                {overview.stats.stored_count.toLocaleString()}
                <span class="text-sm font-normal text-muted">
                    · {formatBytes(overview.stats.stored_bytes)}
                </span>
            </span>
        </div>
        <div class="flex flex-col gap-1 bg-background-100 p-4">
            <span class="text-xs text-muted select-none">Success rate</span>
            <span class="text-lg font-semibold">
                {successRate === null ? "-" : `${successRate}%`}
                {#if overview.stats.total_failed > 0}
                    <span class="text-sm font-normal text-muted">
                        · {overview.stats.total_failed.toLocaleString()} failed
                    </span>
                {/if}
            </span>
        </div>
    </div>

    <Card
        title="Backup History"
        icon="chart-bar"
        description="Encrypted size of the last 30 backups, hover a bar for details"
        class="flex flex-col gap-4"
    >
        <HistoryChart jobs={overview.recent} />
    </Card>

    <Card title="Configuration" icon="adjustments">
        <dl class="mt-4 grid gap-4 text-sm sm:grid-cols-2">
            <div>
                <dt class="text-xs text-muted select-none">Storage</dt>
                <dd class="mt-1">{overview.configured ? overview.storage : "Not configured"}</dd>
            </div>
            <div>
                <dt class="text-xs text-muted select-none">Schedule</dt>
                <dd class="mt-1">{describeSchedule(overview.schedule_hours)}</dd>
            </div>
            <div>
                <dt class="text-xs text-muted select-none">Encryption</dt>
                <dd class="mt-1">
                    {overview.encrypted ? "Post-quantum age (ML-KEM-768 + X25519)" : "No passphrase set"}
                </dd>
            </div>
            <div>
                <dt class="text-xs text-muted select-none">Last restore</dt>
                <dd class="mt-1">
                    {#if overview.stats.last_restore_at}
                        <span
                            {@attach tooltip(formatTime(new Date(overview.stats.last_restore_at)))}
                        >
                            {relativeTime(overview.stats.last_restore_at)} ago
                        </span>
                        {#if overview.stats.last_restore_from}
                            <span class="font-mono text-xs text-muted">
                                from {overview.stats.last_restore_from}
                            </span>
                        {/if}
                    {:else}
                        Never
                    {/if}
                </dd>
            </div>
        </dl>
    </Card>
{:else}
    <Card class="py-10 text-center text-sm text-muted">Loading backups...</Card>
{/if}

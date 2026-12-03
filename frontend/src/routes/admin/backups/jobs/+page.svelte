<script lang="ts">
    import {
        BACKUP_STATUS_ICONS,
        BACKUP_STATUS_LABELS,
        BACKUP_STATUS_TONES,
        formatBytes,
        jobDuration,
        jobLabel,
    } from "@/backups";
    import Badge from "@/components/badge.svelte";
    import Button from "@/components/button.svelte";
    import Card from "@/components/card.svelte";
    import ConfirmModal from "@/components/confirm-modal.svelte";
    import Icon from "@/components/icon.svelte";
    import Menu, { type MenuItem } from "@/components/menu.svelte";
    import Modal from "@/components/modal.svelte";
    import PageHeader from "@/components/page-header.svelte";
    import Pagination from "@/components/pagination.svelte";
    import Segmented from "@/components/segmented.svelte";
    import { hasPermission } from "@/index";
    import * as star from "@/star";
    import { tooltip } from "@/tooltip";
    import { formatTime, relativeTime } from "@/utils";
    import { onMount } from "svelte";
    import { toast } from "svelte-sonner";
    import RestoreModal from "../components/restore-modal.svelte";

    const canWrite = hasPermission("admin:backup:write");
    const canRestore = hasPermission("admin:backup:restore");

    let jobs = $state<star.BackupJob[]>([]);
    let kind = $state<star.BackupJobKind | "">("");
    let page = $state(1);
    let loaded = $state(false);
    let starting = $state(false);
    let syncing = $state(false);
    let selected = $state<star.BackupJob | null>(null);

    let detailsModal = $state<Modal>();
    let deleteModal = $state<ConfirmModal>();
    let restoreModal = $state<RestoreModal>();

    const running = $derived(jobs.some((job) => job.status === "running"));

    const load = async () => {
        const result = await star.getBackupJobs(page, kind);
        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        jobs = result;
        loaded = true;
    };

    onMount(() => {
        load();

        const interval = setInterval(() => {
            if (running) load();
        }, 3000);

        return () => clearInterval(interval);
    });

    const changeKind = (value: star.BackupJobKind | "") => {
        kind = value;
        page = 1;
        loaded = false;
        load();
    };

    const changePage = (delta: number) => {
        page += delta;
        loaded = false;
        load();
    };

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

    const sync = async () => {
        syncing = true;
        const result = await star.syncBackups();
        syncing = false;

        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        if (result.rejected > 0) {
            toast.warning(
                `Imported ${result.imported} backups, ${result.rejected} failed their integrity check and were skipped`,
            );
        } else {
            toast.success(`Imported ${result.imported} backups from storage`);
        }

        await load();
    };

    const download = async (job: star.BackupJob) => {
        const result = await star.getBackupDownloadUrl(job.id);
        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        window.location.href = result.url;
    };

    const remove = async () => {
        if (!selected) return false;

        const result = await star.deleteBackup(selected.id);
        if ("error" in result) {
            toast.error(result.message);
            return false;
        }

        toast.success(selected.kind === "backup" ? "Deleted the backup" : "Removed the job");
        selected = null;
        await load();
    };

    const restorable = (job: star.BackupJob) =>
        job.kind === "backup" && job.status === "succeeded" && job.object_key !== null;

    const actions = (job: star.BackupJob): MenuItem[] => {
        const items: MenuItem[] = [
            {
                label: "Details",
                icon: "info-circle",
                onclick: () => {
                    selected = job;
                    detailsModal?.open();
                },
            },
        ];

        if (canRestore && restorable(job)) {
            items.push(
                { label: "Download", icon: "download", onclick: () => download(job) },
                { label: "Restore", icon: "restore", onclick: () => restoreModal?.open(job) },
            );
        }

        if (canWrite && job.status !== "running") {
            items.push({
                label: job.kind === "backup" && job.object_key ? "Delete backup" : "Remove from history",
                icon: "trash",
                danger: true,
                group: "danger",
                onclick: () => {
                    selected = job;
                    deleteModal?.open();
                },
            });
        }

        return items;
    };
</script>

<PageHeader
    title="Backup Jobs"
    description="Every backup and restore, including the ones Star ran on its own schedule"
>
    {#snippet actions()}
        {#if canWrite}
            <Button
                variant="secondary"
                loading={syncing}
                onclick={sync}
                {@attach tooltip("Adds backups found in storage that this server doesn't know about, such as ones from another instance")}
            >
                <Icon icon="cloud-download" />
                Import
            </Button>
            <Button loading={starting} disabled={starting || running} onclick={startBackup}>
                <Icon icon="database-export" />
                Back up now
            </Button>
        {/if}
    {/snippet}
</PageHeader>

<div class="flex flex-col gap-3">
    <Segmented
        bind:value={() => kind, changeKind}
        label="Job kind"
        options={[
            { value: "", label: "All" },
            { value: "backup", label: "Backups" },
            { value: "restore", label: "Restores" },
        ]}
    />

    <Card class="p-2 sm:p-3">
        <table class="w-full text-sm">
            <thead>
                <tr class="hover:bg-transparent">
                    <th class="px-3 text-xs font-medium text-muted select-none">Job</th>
                    <th class="px-3 text-xs font-medium text-muted select-none max-sm:hidden">
                        Started
                    </th>
                    <th class="px-3 text-xs font-medium text-muted select-none max-md:hidden">
                        Duration
                    </th>
                    <th class="px-3 text-xs font-medium text-muted select-none text-right! max-sm:hidden">
                        Size
                    </th>
                    <th class="w-0"></th>
                </tr>
            </thead>
            <tbody>
                {#each jobs as job (job.id)}
                    <tr
                        class="cursor-pointer hover:bg-background-200/40! dark:hover:bg-hover!"
                        onclick={() => {
                            selected = job;
                            detailsModal?.open();
                        }}
                    >
                        <td class="w-full max-w-0 px-3 py-2.5">
                            <div class="flex items-center gap-3">
                                <div
                                    class="flex size-8 shrink-0 items-center justify-center rounded-md bg-background-200/80"
                                >
                                    <Icon
                                        icon={job.kind === "restore" ? "restore" : "database"}
                                        class="text-lg"
                                    />
                                </div>
                                <div class="min-w-0">
                                    <div class="flex flex-wrap items-center gap-2">
                                        <span class="font-medium">{jobLabel(job)}</span>
                                        <Badge tone={BACKUP_STATUS_TONES[job.status]}>
                                            <Icon
                                                icon={BACKUP_STATUS_ICONS[job.status]}
                                                class={job.status === "running" ? "animate-spin" : ""}
                                            />
                                            {BACKUP_STATUS_LABELS[job.status]}
                                        </Badge>
                                    </div>
                                    <p class="truncate font-mono text-xs text-muted">
                                        {job.id}
                                        <span class="font-sans sm:hidden">
                                            · {relativeTime(job.started_at)} ago
                                        </span>
                                    </p>
                                </div>
                            </div>
                        </td>
                        <td class="px-3 whitespace-nowrap text-muted max-sm:hidden">
                            <span {@attach tooltip(formatTime(new Date(job.started_at)))}>
                                {relativeTime(job.started_at)} ago
                            </span>
                        </td>
                        <td class="px-3 whitespace-nowrap font-mono text-muted max-md:hidden">
                            {jobDuration(job) ?? "-"}
                        </td>
                        <td class="px-3 text-right whitespace-nowrap font-mono max-sm:hidden">
                            {job.size_bytes > 0 ? formatBytes(job.size_bytes) : "-"}
                        </td>
                        <td class="px-3" onclick={(event) => event.stopPropagation()}>
                            <Menu items={actions(job)} label="Actions for {job.id}" />
                        </td>
                    </tr>
                {:else}
                    <tr class="hover:bg-transparent">
                        <td colspan="5" class="py-10 text-center text-muted">
                            {loaded ? "No backup jobs yet." : "Loading jobs..."}
                        </td>
                    </tr>
                {/each}
            </tbody>
        </table>
    </Card>

    <Pagination
        {page}
        hasNext={jobs.length === 20}
        {loaded}
        onprevious={() => changePage(-1)}
        onnext={() => changePage(1)}
    />
</div>

<Modal bind:this={detailsModal} button class="sm:w-xl">
    {#if selected}
        <div class="flex flex-col gap-5">
            <div class="flex flex-col gap-1 pr-8">
                <h1 class="text-xl font-semibold">{jobLabel(selected)}</h1>
                <div class="flex flex-wrap items-center gap-2">
                    <Badge tone={BACKUP_STATUS_TONES[selected.status]}>
                        {BACKUP_STATUS_LABELS[selected.status]}
                    </Badge>
                    <span class="font-mono text-xs text-muted">{selected.id}</span>
                </div>
            </div>

            {#if selected.error_message}
                <pre
                    class="overflow-x-auto whitespace-pre-wrap rounded-md border border-danger-accent/30 bg-danger-accent/5 p-3 font-mono text-xs text-danger dark:border-red-400/30 dark:bg-red-400/5 dark:text-red-200">{selected.error_message}</pre>
            {/if}

            <dl class="grid grid-cols-2 gap-4 text-sm">
                <div>
                    <dt class="text-xs text-muted select-none">Started</dt>
                    <dd class="mt-1">{formatTime(new Date(selected.started_at))}</dd>
                </div>
                <div>
                    <dt class="text-xs text-muted select-none">Duration</dt>
                    <dd class="mt-1 font-mono">{jobDuration(selected) ?? "-"}</dd>
                </div>
                {#if selected.status === "succeeded"}
                    <div>
                        <dt class="text-xs text-muted select-none">Encrypted size</dt>
                        <dd class="mt-1 font-mono">{formatBytes(selected.size_bytes)}</dd>
                    </div>
                    <div>
                        <dt class="text-xs text-muted select-none">Data</dt>
                        <dd class="mt-1 font-mono">
                            {formatBytes(selected.data_bytes)} · {selected.row_count.toLocaleString()} rows
                        </dd>
                    </div>
                    <div>
                        <dt class="text-xs text-muted select-none">Schema version</dt>
                        <dd class="mt-1 font-mono">{selected.schema_version}</dd>
                    </div>
                    <div>
                        <dt class="text-xs text-muted select-none">Star version</dt>
                        <dd class="mt-1 font-mono">{selected.star_version || "-"}</dd>
                    </div>
                    <div>
                        <dt class="text-xs text-muted select-none">Signing key</dt>
                        <dd class="mt-1 font-mono">{selected.key_id}</dd>
                    </div>
                {/if}
                {#if selected.source_id}
                    <div>
                        <dt class="text-xs text-muted select-none">Restored from</dt>
                        <dd class="mt-1 font-mono">{selected.source_id}</dd>
                    </div>
                {/if}
                {#if selected.object_key}
                    <div class="col-span-2">
                        <dt class="text-xs text-muted select-none">Object</dt>
                        <dd class="mt-1 break-all font-mono text-xs">{selected.object_key}</dd>
                    </div>
                {/if}
            </dl>
        </div>
    {/if}
</Modal>

<ConfirmModal
    bind:this={deleteModal}
    title={selected?.kind === "backup" && selected.object_key ? "Delete backup" : "Remove job"}
    confirmLabel={selected?.kind === "backup" && selected.object_key ? "Delete backup" : "Remove job"}
    confirmText={selected?.kind === "backup" && selected.object_key ? "delete" : undefined}
    onconfirm={remove}
>
    {#if selected?.kind === "backup" && selected.object_key}
        The encrypted backup and its manifest are removed from storage. This
        can't be undone.
    {:else}
        The job is removed from the history, nothing in storage changes.
    {/if}
</ConfirmModal>

<RestoreModal bind:this={restoreModal} />

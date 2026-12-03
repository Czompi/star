<script lang="ts">
    import { BACKUP_STATUS_LABELS, formatBytes, jobDuration, jobLabel } from "@/backups";
    import type { BackupJob } from "@/star";
    import { formatTime } from "@/utils";

    const { jobs }: { jobs: BackupJob[] } = $props();

    let width = $state(0);
    let hovered = $state<number | null>(null);

    const finished = $derived(
        jobs.filter((job) => job.status !== "running").toReversed(),
    );

    const largest = $derived(
        Math.max(1, ...finished.map((job) => job.size_bytes)),
    );

    const ceiling = $derived(largest * 1.15);
    const plotWidth = $derived(Math.max(0, width - 72));
    const plotHeight = 200 - 12 - 28;
    const baseline = 200 - 28;

    const slot = $derived(finished.length > 0 ? plotWidth / finished.length : 0);
    const barWidth = $derived(Math.max(2, Math.min(24, slot - 2)));

    const ticks = $derived([0, 0.5, 1].map((fraction) => ceiling * fraction));

    const y = (bytes: number) => baseline - (bytes / ceiling) * plotHeight;
    const center = (index: number) => 64 + slot * index + slot / 2;

    const barPath = (index: number, bytes: number) => {
        const x = center(index) - barWidth / 2;
        const top = y(bytes);
        const radius = Math.min(4, barWidth / 2, baseline - top);

        return [
            `M ${x} ${baseline}`,
            `V ${top + radius}`,
            `Q ${x} ${top} ${x + radius} ${top}`,
            `H ${x + barWidth - radius}`,
            `Q ${x + barWidth} ${top} ${x + barWidth} ${top + radius}`,
            `V ${baseline}`,
            "Z",
        ].join(" ");
    };

    const shortDate = new Intl.DateTimeFormat(undefined, {
        month: "short",
        day: "numeric",
    });

    const active = $derived(hovered === null ? null : finished[hovered]);
    const tooltipLeft = $derived.by(() => {
        if (hovered === null) return 0;

        const x = center(hovered);
        return x + 16 + 192 > width ? x - 16 - 192 : x + 16;
    });
</script>

<div class="flex flex-col gap-3">
    <div class="flex items-center gap-4 text-xs text-muted select-none">
        <span class="flex items-center gap-1.5">
            <span class="size-2.5 rounded-sm bg-primary"></span>
            Backup size
        </span>
        <span class="flex items-center gap-1.5">
            <svg viewBox="0 0 10 10" class="size-2.5" aria-hidden="true">
                <path
                    d="M2 2 L8 8 M8 2 L2 8"
                    class="stroke-danger-accent dark:stroke-[#d9434f]"
                    stroke-width="2"
                    stroke-linecap="round"
                />
            </svg>
            Failed run
        </span>
    </div>

    <div class="relative h-[200px]" bind:clientWidth={width}>
        {#if width > 0 && finished.length > 0}
            <svg
                {width}
                height={200}
                role="img"
                aria-label="Size of the last {finished.length} backups"
                class="select-none"
                onmouseleave={() => (hovered = null)}
            >
                {#each ticks as tick (tick)}
                    <line
                        x1={64}
                        x2={width - 8}
                        y1={y(tick)}
                        y2={y(tick)}
                        class="stroke-background-200"
                        stroke-width="1"
                    />
                    <text
                        x={56}
                        y={y(tick)}
                        text-anchor="end"
                        dominant-baseline="middle"
                        class="fill-muted text-[11px] font-mono"
                    >
                        {formatBytes(tick)}
                    </text>
                {/each}

                {#each finished as job, index (job.id)}
                    {#if job.status === "failed"}
                        <path
                            d="M {center(index) - 4} {baseline - 12} L {center(index) + 4} {baseline - 4} M {center(index) + 4} {baseline - 12} L {center(index) - 4} {baseline - 4}"
                            class="stroke-danger-accent dark:stroke-[#d9434f]"
                            stroke-width="2"
                            stroke-linecap="round"
                        />
                    {:else}
                        <path
                            d={barPath(index, job.size_bytes)}
                            class="fill-primary transition-opacity"
                            opacity={hovered === null || hovered === index ? 1 : 0.45}
                        />
                    {/if}

                    <rect
                        role="presentation"
                        x={64 + slot * index}
                        y={12}
                        width={slot}
                        height={plotHeight}
                        fill="transparent"
                        onmouseenter={() => (hovered = index)}
                    />
                {/each}

                {#if finished.length > 0}
                    <text
                        x={64}
                        y={192}
                        class="fill-muted text-[11px]"
                    >
                        {shortDate.format(new Date(finished[0].started_at))}
                    </text>
                    <text
                        x={width - 8}
                        y={192}
                        text-anchor="end"
                        class="fill-muted text-[11px]"
                    >
                        {shortDate.format(
                            new Date(finished[finished.length - 1].started_at),
                        )}
                    </text>
                {/if}
            </svg>
        {/if}

        {#if active}
            <div
                class="pointer-events-none absolute top-0 z-10 w-48 rounded-md border border-background-200 bg-background-100 px-3 py-2 text-xs shadow-lg shadow-black/40"
                style:left="{tooltipLeft}px"
            >
                <p class="font-medium">{jobLabel(active)}</p>
                <p class="text-muted">{formatTime(new Date(active.started_at))}</p>
                <dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
                    <dt class="text-muted">Status</dt>
                    <dd class="text-right">{BACKUP_STATUS_LABELS[active.status]}</dd>
                    {#if active.status === "succeeded"}
                        <dt class="text-muted">Size</dt>
                        <dd class="text-right font-mono">{formatBytes(active.size_bytes)}</dd>
                    {/if}
                    {#if jobDuration(active)}
                        <dt class="text-muted">Duration</dt>
                        <dd class="text-right font-mono">{jobDuration(active)}</dd>
                    {/if}
                </dl>
            </div>
        {/if}

        {#if finished.length === 0}
            <p class="absolute inset-0 flex items-center justify-center text-sm text-muted">
                No backups have finished yet.
            </p>
        {/if}
    </div>
</div>

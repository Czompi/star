<script lang="ts">
    import { branding } from "@/branding";
    import { goto } from "$app/navigation";
    import { resolve } from "$app/paths";
    import * as star from "$lib/star";
    import Badge, { type BadgeTone } from "@/components/badge.svelte";
    import Button from "@/components/button.svelte";
    import Card from "@/components/card.svelte";
    import ConfirmModal from "@/components/confirm-modal.svelte";
    import Icon from "@/components/icon.svelte";
    import Modal from "@/components/modal.svelte";
    import PageHeader from "@/components/page-header.svelte";
    import { hasPermission } from "@/index";
    import { tooltip } from "@/tooltip";
    import { formatTime, relativeTime } from "@/utils";
    import { onMount } from "svelte";
    import { toast } from "svelte-sonner";

    const canResolve = hasPermission("admin:alert:resolve");

    const severityTones: Record<star.SecurityAlertSeverity, BadgeTone> = {
        high: "danger",
        medium: "warning",
        low: "info",
    };

    let alerts = $state<star.SecurityAlert[]>([]);
    let status = $state<"open" | "all">("open");
    let page = $state(1);
    let loaded = $state(false);
    let hasMore = $state(false);
    let expanded = $state<string | null>(null);
    let resolving = $state<{ id: string; action: ResolutionAction } | null>(
        null,
    );

    const load = async (next: number) => {
        const result = await star.getSecurityAlerts(next, status);

        alerts = next === 1 ? result : [...alerts, ...result];
        hasMore = result.length === 25;
        page = next;
        loaded = true;
    };

    onMount(() => {
        if (!hasPermission("admin:alert:read")) return goto("/");
        load(1);
    });

    const switchStatus = (value: "open" | "all") => {
        if (status === value) return;

        status = value;
        loaded = false;
        load(1);
    };

    const integrityKinds = [
        "integrity.record.tampered",
        "integrity.user.security_state_changed",
    ];

    const reviewable = (alert: star.SecurityAlert) =>
        integrityKinds.includes(alert.kind) &&
        typeof alert.data?.record === "string" &&
        alert.data.record !== "" &&
        alert.data.deleted !== true;

    const resolutionMessages = {
        resolve: "Marked the alert as resolved",
        trust: "Trusted the record and resolved the alert",
        discard: "Discarded the record and resolved the alert",
    };

    type ResolutionAction = keyof typeof resolutionMessages;

    let reviewModal = $state<Modal>();
    let discardModal = $state<ConfirmModal>();
    let selected = $state<star.SecurityAlert | null>(null);

    const selectedRecord = $derived(String(selected?.data?.record ?? ""));
    const selectedTable = $derived(String(selected?.data?.table ?? ""));
    const reviewing = $derived(
        resolving !== null && resolving.id === selected?.id,
    );

    const resolveAlert = async (
        alert: star.SecurityAlert,
        action: ResolutionAction = "resolve",
    ) => {
        resolving = { id: alert.id, action };
        const result = await star.resolveSecurityAlert(alert.id, action);
        resolving = null;

        if ("error" in result) {
            toast.error(result.message);
            return false;
        }

        alerts =
            status === "open"
                ? alerts.filter((it) => it.id !== alert.id)
                : alerts.map((it) => (it.id === alert.id ? result : it));

        toast.success(resolutionMessages[action]);
        return true;
    };

    const startResolve = (alert: star.SecurityAlert) => {
        if (!reviewable(alert)) {
            resolveAlert(alert);
            return;
        }

        selected = alert;
        reviewModal?.open();
    };

    const review = async (action: ResolutionAction) => {
        if (!selected) return;

        const resolved = await resolveAlert(selected, action);
        if (resolved) reviewModal?.close();
    };

    const startDiscard = () => {
        reviewModal?.close();
        discardModal?.open();
    };
</script>

<PageHeader
    title="Security Alerts"
    description="Events {$branding.name} detected that should never happen during normal use and need review"
>
    {#snippet actions()}
        <Button
            variant={status === "open" ? "primary" : "secondary"}
            onclick={() => switchStatus("open")}
        >
            Open
        </Button>
        <Button
            variant={status === "all" ? "primary" : "secondary"}
            onclick={() => switchStatus("all")}
        >
            All
        </Button>
    {/snippet}
</PageHeader>

<div class="flex flex-col gap-3">
    {#each alerts as alert (alert.id)}
        <Card class="flex flex-col gap-3 p-4">
            <div
                class="grid grid-cols-[auto_minmax(0,1fr)] items-start gap-3 sm:grid-cols-[auto_minmax(0,1fr)_auto]"
            >
                <Icon
                    icon={alert.resolved_at ? "shield-check" : "shield-exclamation"}
                    class="mt-0.5 shrink-0 text-lg {alert.resolved_at
                        ? 'text-muted'
                        : 'text-red-300'}"
                />
                <div class="min-w-0">
                    <div class="flex flex-wrap items-center gap-2">
                        <Badge tone={severityTones[alert.severity]}>
                            {alert.severity}
                        </Badge>
                        <Badge>{alert.kind}</Badge>
                        {#if alert.resolved_at}
                            <Badge
                                tone="success"
                                title="Resolved {formatTime(
                                    new Date(alert.resolved_at),
                                )}"
                            >
                                resolved
                            </Badge>
                        {/if}
                    </div>
                    <p class="mt-2 text-sm">{alert.message}</p>
                    <div
                        class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted"
                    >
                        <span
                            {@attach tooltip(
                                formatTime(new Date(alert.created_at)),
                            )}
                        >
                            {relativeTime(alert.created_at)} ago
                        </span>
                        {#if alert.user_id}
                            <a
                                href={resolve("/admin/users/[user]", {
                                    user: alert.user_id,
                                })}
                                class="font-mono hover:text-foreground transition-colors"
                            >
                                {alert.user_id}
                            </a>
                        {/if}
                        {#if alert.application}
                            <a
                                href={resolve("/admin/apps/[app]", {
                                    app: alert.application,
                                })}
                                class="font-mono hover:text-foreground transition-colors"
                            >
                                {alert.application}
                            </a>
                        {/if}
                        {#if alert.data}
                            <button
                                type="button"
                                class="hover:text-foreground transition-colors"
                                onclick={() =>
                                    (expanded =
                                        expanded === alert.id
                                            ? null
                                            : alert.id)}
                            >
                                {expanded === alert.id
                                    ? "Hide details"
                                    : "Show details"}
                            </button>
                        {/if}
                    </div>
                </div>
                {#if canResolve && !alert.resolved_at}
                    <Button
                        variant="secondary"
                        class="col-start-2 justify-self-start sm:col-start-3"
                        loading={resolving?.id === alert.id}
                        onclick={() => startResolve(alert)}
                    >
                        Resolve
                    </Button>
                {/if}
            </div>

            {#if expanded === alert.id && alert.data}
                <pre
                    class="overflow-x-auto rounded-md bg-background-200/60 p-3 font-mono text-xs">{JSON.stringify(
                        alert.data,
                        null,
                        2,
                    )}</pre>
            {/if}
        </Card>
    {:else}
        <Card class="py-10 text-center text-sm text-muted">
            {#if !loaded}
                Loading alerts...
            {:else if status === "open"}
                No open security alerts.
            {:else}
                No security alerts have been raised.
            {/if}
        </Card>
    {/each}

    {#if hasMore}
        <Button variant="secondary" class="self-center" onclick={() => load(page + 1)}>
            Load more
        </Button>
    {/if}
</div>

<Modal bind:this={reviewModal} button>
    <div class="flex flex-col gap-6">
        <div class="flex flex-col gap-1 pr-8">
            <h1 class="text-xl font-semibold">Resolve this alert?</h1>
            <div class="flex flex-col gap-2 text-sm text-muted">
                {#if selected?.kind === "integrity.user.security_state_changed"}
                    <p>
                        Trusting accepts the user's current two-factor methods
                        and suspensions as they are now, and they can sign in
                        again. Only do this once you have checked that nothing
                        was removed or added without their knowledge.
                    </p>
                    <p>
                        Resolving without trusting only closes the alert, their
                        sign-ins stay blocked.
                    </p>
                {:else}
                    <p>
                        Trusting signs the <span class="font-mono text-foreground"
                            >{selectedTable}</span
                        >
                        record
                        <span class="font-mono text-foreground"
                            >{selectedRecord}</span
                        > again with its current contents and it stops being ignored.
                        Only do this once you have checked that its contents are
                        legitimate.
                    </p>
                    <p>
                        Discarding permanently deletes the record. Resolving
                        without either only closes the alert, the record stays
                        ignored.
                    </p>
                {/if}
            </div>
        </div>

        <div class="flex flex-wrap items-center gap-2">
            {#if selected?.kind === "integrity.record.tampered"}
                <Button
                    type="button"
                    variant="danger"
                    disabled={reviewing}
                    onclick={startDiscard}
                >
                    Discard
                </Button>
            {/if}
            <div class="ml-auto flex items-center gap-2">
                <Button
                    type="button"
                    variant="secondary"
                    loading={reviewing && resolving?.action === "resolve"}
                    disabled={reviewing}
                    onclick={() => review("resolve")}
                >
                    Resolve only
                </Button>
                <Button
                    type="button"
                    variant="primary"
                    loading={reviewing && resolving?.action === "trust"}
                    disabled={reviewing}
                    onclick={() => review("trust")}
                >
                    Trust
                </Button>
            </div>
        </div>
    </div>
</Modal>

<ConfirmModal
    bind:this={discardModal}
    title="Discard this record?"
    confirmLabel="Discard record"
    confirmText={selectedRecord}
    onconfirm={() => (selected ? resolveAlert(selected, "discard") : false)}
>
    The <span class="font-mono text-foreground">{selectedTable}</span>
    record is permanently deleted, along with anything that depends on it. Discarding
    a user record deletes that user.
</ConfirmModal>

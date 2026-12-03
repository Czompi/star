<script lang="ts" module>
    const tones = {
        warning: {
            container: "border-warning-accent/30 bg-warning-accent/5",
            icon: "text-warning",
            title: "text-warning-strong",
        },
        info: {
            container: "border-info-accent/30 bg-info-accent/5",
            icon: "text-info",
            title: "text-info-strong",
        },
        danger: {
            container: "border-danger-accent/30 bg-danger-accent/5",
            icon: "text-danger",
            title: "text-danger-strong",
        },
    } as const;

    export type NoticeTone = keyof typeof tones;
</script>

<script lang="ts">
    import { cn } from "@/utils";
    import type { Snippet } from "svelte";
    import type { ClassValue } from "svelte/elements";
    import Icon from "./icon.svelte";

    const {
        tone = "warning",
        icon,
        title,
        class: className,
        children,
        actions,
    }: {
        tone?: NoticeTone;
        icon: string;
        title?: string;
        class?: ClassValue;
        children?: Snippet;
        actions?: Snippet;
    } = $props();

    const styles = $derived(tones[tone]);
</script>

<div
    class={cn(
        "flex gap-3 rounded-lg border px-4 py-3 text-sm leading-5",
        actions ? "items-center" : "items-start",
        styles.container,
        className,
    )}
>
    <span class="flex h-5 shrink-0 items-center">
        <Icon {icon} class={cn("leading-none", styles.icon)} />
    </span>
    <p class="min-w-0 break-words">
        {#if title}
            <span class={cn("font-medium", styles.title)}>{title}</span>
        {/if}
        <span class="text-foreground/80">{@render children?.()}</span>
    </p>
    {#if actions}
        <div class="ml-auto flex shrink-0 items-center gap-2">
            {@render actions()}
        </div>
    {/if}
</div>

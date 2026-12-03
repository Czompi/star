<script lang="ts" module>
    const tones = {
        neutral: "border-background-200 text-foreground/80",
        primary: "border-primary/40 text-primary-text",
        success: "border-success-accent/30 text-success",
        warning: "border-warning-accent/30 text-warning",
        danger: "border-danger-accent/30 text-danger",
        info: "border-info-accent/30 text-info",
    } as const;

    export type BadgeTone = keyof typeof tones;
</script>

<script lang="ts">
    import { tooltip } from "@/tooltip";
    import { cn } from "@/utils";
    import type { Snippet } from "svelte";
    import type { ClassValue } from "svelte/elements";

    const {
        tone = "neutral",
        title,
        class: className,
        children,
    }: {
        tone?: BadgeTone;
        title?: string;
        class?: ClassValue;
        children?: Snippet;
    } = $props();
</script>

<span
    {@attach tooltip(title)}
    class={cn(
        "inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[0.7rem] leading-none whitespace-nowrap select-none",
        tones[tone],
        className,
    )}
>
    {@render children?.()}
</span>

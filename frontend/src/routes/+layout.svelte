<script lang="ts">
    import { page } from "$app/state";
    import favicon from "$lib/assets/favicon.svg";
    import { branding, loadBranding } from "@/branding";
    import { Toaster } from "@/components/ui/sonner";
    import { isLoggedIn, restoreSession } from "@/index";
    import { onMount } from "svelte";
    import "./layout.css";

    let { children } = $props();

    const PUBLIC_ROUTES = [
        "/login",
        "/register",
        "/verify",
        "/forgot-password",
        "/reset-password",
        "/oauth/authorize",
        "/device",
    ];

    let ready = $state(false);

    onMount(async () => {
        await Promise.all([restoreSession(), loadBranding()]);

        const isPublic =
            PUBLIC_ROUTES.includes(page.url.pathname) ||
            page.url.pathname.startsWith("/invite/");

        if (!isPublic && !isLoggedIn()) {
            location.href = "/login";
            return;
        }

        ready = true;
    });
</script>

<svelte:head>
    <title>{$branding.name}</title>
    <link rel="icon" href={$branding.logo_url ?? favicon} />
</svelte:head>
<Toaster
    position="bottom-right"
    duration={3000}
    theme="system"
    richColors
    style="--normal-bg: var(--color-background-100); --normal-text: var(--color-foreground); --normal-border: var(--color-background-200); --success-bg: var(--normal-bg); --success-border: var(--normal-border); --success-text: var(--color-toast-success); --info-bg: var(--normal-bg); --info-border: var(--normal-border); --info-text: var(--color-toast-info); --warning-bg: var(--normal-bg); --warning-border: var(--normal-border); --warning-text: var(--color-toast-warning); --error-bg: var(--normal-bg); --error-border: var(--normal-border); --error-text: var(--color-toast-danger);"
/>

{#if ready}
    {@render children?.()}
{/if}

<script lang="ts">
    import { goto } from "$app/navigation";
    import { hasPermission } from "@/index";
    import { onMount } from "svelte";

    let { children } = $props();

    let allowed = $state(false);

    onMount(() => {
        if (!hasPermission("admin:backup:read")) return goto("/");
        allowed = true;
    });
</script>

{#if allowed}
    {@render children()}
{/if}

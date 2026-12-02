<script lang="ts">
    import Sidebar from "@/components/sidebar/index.svelte";
    import Button from "@/components/button.svelte";
    import Notice from "@/components/notice.svelte";
    import { getMfaFactors } from "@/star";
    import { user, syncUser } from "@/index";
    import { onMount } from "svelte";
    import { goto } from "$app/navigation";
    import { resolve } from "$app/paths";

    let { children } = $props();

    let mfaRequired = $state(false);

    onMount(async () => {
        const synced = await syncUser();
        if (!synced) return goto("/login");

        const mfa = await getMfaFactors();
        mfaRequired = mfa?.required ?? false;
    });
</script>

{#if $user}
    <Sidebar>
        <div class="flex flex-col md:w-3xl mx-auto py-12 px-4 gap-8">
            {#if mfaRequired}
                <Notice
                    tone="danger"
                    icon="shield-lock"
                    title="Two-factor authentication required."
                >
                    Administrator access stays unavailable until you add an
                    authenticator app or a passkey to your account.

                    {#snippet actions()}
                        <Button
                            variant="secondary"
                            onclick={() => goto(resolve("/security"))}
                        >
                            Set up
                        </Button>
                    {/snippet}
                </Notice>
            {/if}

            {@render children()}
        </div>
    </Sidebar>
{/if}

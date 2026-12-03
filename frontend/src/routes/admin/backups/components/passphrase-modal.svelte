<script lang="ts">
    import Button from "@/components/button.svelte";
    import Input from "@/components/input.svelte";
    import Modal from "@/components/modal.svelte";
    import Notice from "@/components/notice.svelte";
    import { Label } from "@/components/ui/label";
    import * as star from "@/star";
    import { toast } from "svelte-sonner";

    const {
        configured,
        onsaved,
    }: {
        configured: boolean;
        onsaved: (result: star.BackupPassphraseResult) => void;
    } = $props();

    let modal = $state<Modal>();
    let current = $state("");
    let passphrase = $state("");
    let confirmation = $state("");
    let saving = $state(false);

    const issue = $derived.by(() => {
        if (configured && !current) return "Enter the current passphrase";
        if (passphrase.length < 12) return "Use at least 12 characters";
        if (passphrase !== confirmation) return "The passphrases don't match";
        return null;
    });

    export const open = () => {
        current = "";
        passphrase = "";
        confirmation = "";
        modal?.open();
    };

    const save = async (event: Event) => {
        event.preventDefault();
        if (issue || saving) return;

        saving = true;
        const result = await star.setBackupPassphrase(current, passphrase);
        saving = false;

        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        current = "";
        passphrase = "";
        confirmation = "";
        modal?.close();
        onsaved(result);
    };
</script>

<Modal bind:this={modal} button>
    <form class="flex flex-col gap-6" onsubmit={save}>
        <div class="flex flex-col gap-1 pr-8">
            <h1 class="text-xl font-semibold">
                {configured ? "Change backup passphrase" : "Set backup passphrase"}
            </h1>
            <p class="text-sm text-muted">
                {#if configured}
                    Existing backups stay readable, the new passphrase unlocks
                    them too.
                {:else}
                    If storage already holds backups from another server, enter
                    the passphrase they were made with to connect to them.
                {/if}
            </p>
        </div>

        <Notice icon="key" title="Keep this passphrase somewhere safe.">
            It is never stored. Without it no backup can be restored, not even by
            an administrator.
        </Notice>

        {#if configured}
            <div class="grid gap-2">
                <Label for="currentPassphrase" class="select-none">Current passphrase</Label>
                <Input
                    bind:value={current}
                    id="currentPassphrase"
                    type="password"
                    autocomplete="off"
                />
            </div>
        {/if}

        <div class="grid gap-4 sm:grid-cols-2">
            <div class="grid gap-2">
                <Label for="newPassphrase" class="select-none">
                    {configured ? "New passphrase" : "Passphrase"}
                </Label>
                <Input
                    bind:value={passphrase}
                    id="newPassphrase"
                    type="password"
                    autocomplete="new-password"
                />
            </div>
            <div class="grid gap-2">
                <Label for="confirmPassphrase" class="select-none">Confirm</Label>
                <Input
                    bind:value={confirmation}
                    id="confirmPassphrase"
                    type="password"
                    autocomplete="new-password"
                />
            </div>
        </div>

        <div class="flex items-center justify-end gap-2">
            {#if issue && (passphrase || confirmation)}
                <span class="mr-auto text-sm text-muted select-none">{issue}</span>
            {/if}
            <Button type="button" variant="secondary" onclick={() => modal?.close()}>
                Cancel
            </Button>
            <Button type="submit" loading={saving} disabled={issue !== null || saving}>
                {configured ? "Change passphrase" : "Set passphrase"}
            </Button>
        </div>
    </form>
</Modal>

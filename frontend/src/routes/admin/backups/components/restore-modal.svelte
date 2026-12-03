<script lang="ts">
    import { goto } from "$app/navigation";
    import { branding } from "@/branding";
    import { formatBytes, jobLabel } from "@/backups";
    import Button from "@/components/button.svelte";
    import CheckboxCard from "@/components/checkbox-card.svelte";
    import Icon from "@/components/icon.svelte";
    import Input from "@/components/input.svelte";
    import Modal from "@/components/modal.svelte";
    import Notice from "@/components/notice.svelte";
    import { Label } from "@/components/ui/label";
    import { Spinner } from "@/components/ui/spinner";
    import * as star from "@/star";
    import { formatTime } from "@/utils";

    let modal = $state<Modal>();
    let source = $state<star.BackupJob | null>(null);
    let passphrase = $state("");
    let backupFirst = $state(true);
    let typed = $state("");
    let stage = $state<"confirm" | "restoring" | "finished">("confirm");
    let error = $state<string | null>(null);
    let submitting = $state(false);

    const ready = $derived(passphrase.length > 0 && typed === "restore" && !submitting);

    export const open = (job: star.BackupJob) => {
        source = job;
        passphrase = "";
        backupFirst = true;
        typed = "";
        error = null;
        stage = "confirm";
        modal?.open();
    };

    const waitForRestore = async () => {
        while (true) {
            await new Promise((done) => setTimeout(done, 2000));

            const status = await star.getServerStatus();
            if (status && !status.restoring) return;
        }
    };

    const restore = async (event: Event) => {
        event.preventDefault();
        if (!source || !ready) return;

        submitting = true;
        const result = await star.restoreBackup(source.id, passphrase, backupFirst);
        submitting = false;
        passphrase = "";

        if ("error" in result) {
            error = result.message;
            return;
        }

        stage = "restoring";
        await waitForRestore();

        const jobs = await star.getBackupJobs(1, "restore");
        const finished = "error" in jobs ? null : jobs.find((job) => job.id === result.id);

        if (finished?.status === "failed") {
            error = finished.error_message;
            stage = "confirm";
            return;
        }

        stage = "finished";
    };
</script>

<Modal bind:this={modal} button={stage === "confirm"} closable={stage === "confirm"}>
    {#if stage === "confirm" && source}
        <form class="flex flex-col gap-6" onsubmit={restore}>
            <div class="flex flex-col gap-1 pr-8">
                <h1 class="text-xl font-semibold">Restore backup</h1>
                <p class="text-sm text-muted">
                    {jobLabel(source)} from {formatTime(new Date(source.started_at))},
                    {formatBytes(source.size_bytes)}
                </p>
            </div>

            <Notice tone="danger" icon="alert-triangle" title="Every record is replaced.">
                Users, sessions, applications, settings and audit logs return to
                the moment of this backup. Anything created since then is lost
                unless you back it up first. {$branding.name} answers requests
                with an error until the restore finishes, and everyone may need
                to sign in again.
            </Notice>

            {#if error}
                <Notice tone="danger" icon="circle-x" title="The restore failed.">
                    {error}
                </Notice>
            {/if}

            <div class="grid gap-2">
                <Label for="restorePassphrase" class="select-none">Backup passphrase</Label>
                <Input
                    bind:value={passphrase}
                    id="restorePassphrase"
                    type="password"
                    autocomplete="off"
                />
            </div>

            <CheckboxCard bind:checked={backupFirst} title="Back up the current data first">
                Creates a backup of everything as it is now, so this restore can
                be undone.
            </CheckboxCard>

            <label class="grid gap-2 text-sm">
                <span class="select-none">
                    Type <span class="font-mono text-foreground">restore</span> to confirm
                </span>
                <Input bind:value={typed} autocomplete="off" />
            </label>

            <div class="flex items-center justify-end gap-2">
                <Button type="button" variant="secondary" onclick={() => modal?.close()}>
                    Cancel
                </Button>
                <Button type="submit" variant="danger" loading={submitting} disabled={!ready}>
                    Restore backup
                </Button>
            </div>
        </form>
    {:else if stage === "restoring"}
        <div class="flex flex-col items-center gap-4 py-6 text-center">
            <Spinner class="size-8 text-primary" />
            <div class="flex flex-col gap-1">
                <h1 class="text-xl font-semibold">Restoring backup</h1>
                <p class="text-sm text-muted">
                    {backupFirst ? "Backing up the current data, then replacing it." : "Replacing the current data."}
                    Keep this page open, it updates once the restore finishes.
                </p>
            </div>
        </div>
    {:else if stage === "finished"}
        <div class="flex flex-col items-center gap-4 py-6 text-center">
            <Icon icon="circle-check" class="text-4xl text-success dark:text-emerald-300" />
            <div class="flex flex-col gap-1">
                <h1 class="text-xl font-semibold">Backup restored</h1>
                <p class="text-sm text-muted">
                    Your account and session may differ in the restored data, sign
                    in again to continue.
                </p>
            </div>
            <Button onclick={() => goto("/logout")}>Sign in again</Button>
        </div>
    {/if}
</Modal>

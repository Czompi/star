<script lang="ts">
    import { SCHEDULE_OPTIONS } from "@/backups";
    import Badge from "@/components/badge.svelte";
    import Button from "@/components/button.svelte";
    import Card from "@/components/card.svelte";
    import CheckboxCard from "@/components/checkbox-card.svelte";
    import Copy from "@/components/copy.svelte";
    import Icon from "@/components/icon.svelte";
    import Input from "@/components/input.svelte";
    import Notice from "@/components/notice.svelte";
    import NumberField from "@/components/number-field.svelte";
    import Segmented from "@/components/segmented.svelte";
    import Select from "@/components/select.svelte";
    import SettingsForm from "@/components/settings-form.svelte";
    import { Label } from "@/components/ui/label";
    import { hasPermission } from "@/index";
    import * as star from "@/star";
    import { downloadFile } from "@/utils";
    import { onMount } from "svelte";
    import { toast } from "svelte-sonner";
    import PassphraseModal from "../components/passphrase-modal.svelte";

    const canWrite = hasPermission("admin:backup:write");
    const canRestore = hasPermission("admin:backup:restore");

    let saved = $state<star.BackupSettings | null>(null);

    let provider = $state<star.BackupProvider>("disabled");
    let endpoint = $state("");
    let region = $state("");
    let bucket = $state("");
    let prefix = $state("");
    let accessKey = $state("");
    let secretKey = $state("");
    let pathStyle = $state(false);
    let schedule = $state("24");
    let retentionCount = $state("14");
    let retentionDays = $state("0");

    let testing = $state(false);
    let downloading = $state(false);
    let passphraseModal = $state<PassphraseModal>();

    const reset = (settings: star.BackupSettings) => {
        saved = settings;
        provider = settings.provider;
        endpoint = settings.s3_endpoint;
        region = settings.s3_region;
        bucket = settings.s3_bucket;
        prefix = settings.s3_prefix;
        accessKey = settings.s3_access_key;
        secretKey = "";
        pathStyle = settings.s3_path_style;
        schedule = String(settings.schedule_hours);
        retentionCount = String(settings.retention_count);
        retentionDays = String(settings.retention_days);
    };

    onMount(async () => {
        const result = await star.getBackupSettings();
        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        reset(result);
    });

    const parsedCount = $derived(Number(retentionCount));
    const parsedDays = $derived(Number(retentionDays));

    const dirty = $derived(
        saved !== null &&
            (provider !== saved.provider ||
                endpoint.trim() !== saved.s3_endpoint ||
                region.trim() !== saved.s3_region ||
                bucket.trim() !== saved.s3_bucket ||
                prefix.trim() !== saved.s3_prefix ||
                accessKey.trim() !== saved.s3_access_key ||
                secretKey.trim() !== "" ||
                pathStyle !== saved.s3_path_style ||
                Number(schedule) !== saved.schedule_hours ||
                parsedCount !== saved.retention_count ||
                parsedDays !== saved.retention_days),
    );

    const storageIssue = $derived.by(() => {
        if (provider !== "s3") return null;
        if (!bucket.trim()) return "S3 requires a bucket";
        if (!accessKey.trim()) return "S3 requires an access key";
        if (!secretKey.trim() && !saved?.has_s3_secret_key) return "S3 requires a secret key";

        if (endpoint.trim() && !/^https?:\/\/[^/]+/.test(endpoint.trim())) {
            return "The endpoint must be a full URL, such as https://s3.example.com";
        }

        return null;
    });

    const issue = $derived.by(() => {
        if (!Number.isInteger(parsedCount) || parsedCount < 0 || parsedCount > 1000) {
            return "Keep between 0 and 1000 backups";
        }

        if (!Number.isInteger(parsedDays) || parsedDays < 0 || parsedDays > 3650) {
            return "Backups can be kept for up to 3650 days";
        }

        return storageIssue;
    });

    const changes = $derived.by(() => {
        const request: star.UpdateBackupSettingsRequest = {
            provider,
            s3_endpoint: endpoint.trim(),
            s3_region: region.trim(),
            s3_bucket: bucket.trim(),
            s3_prefix: prefix.trim(),
            s3_access_key: accessKey.trim(),
            s3_path_style: pathStyle,
            schedule_hours: Number(schedule),
            retention_count: parsedCount,
            retention_days: parsedDays,
        };

        if (secretKey.trim()) request.s3_secret_key = secretKey.trim();
        return request;
    });

    const save = async () => {
        const result = await star.updateBackupSettings(changes);
        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        reset(result);
        toast.success("Saved the backup settings");
    };

    const test = async () => {
        testing = true;
        const result = await star.testBackupStorage(changes);
        testing = false;

        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        toast.success("Star can write, read, list and delete objects in this storage");
    };

    const passphraseSaved = async (result: star.BackupPassphraseResult) => {
        const wasConfigured = saved?.encryption.configured ?? false;
        reset(result.settings);

        if (!result.connected) {
            toast.success(wasConfigured ? "Changed the backup passphrase" : "Set the backup passphrase");
            return;
        }

        const synced = await star.syncBackups();
        const imported = "error" in synced ? 0 : synced.imported;
        toast.success(`Connected to the existing backups in storage and imported ${imported}`);
    };

    const downloadKey = async () => {
        downloading = true;
        const result = await star.downloadRecoveryKey();
        downloading = false;

        if ("error" in result) {
            toast.error(result.message);
            return;
        }

        downloadFile(result.blob, result.filename);
    };

    const offlineCommand = $derived(
        `age -d -i star-recovery-key-${saved?.encryption.fingerprint ?? ""}.age backup.tar.zst.age | zstd -d | tar -x`,
    );
</script>

{#if saved}
    <SettingsForm
        title="Backup Settings"
        description="Where encrypted backups are stored, how often they run and how long they are kept"
        permission="admin:backup:write"
        {dirty}
        {issue}
        onsave={save}
        ondiscard={() => saved && reset(saved)}
    >
        <Card
            title="Encryption"
            icon="lock"
            description="Backups are compressed, then encrypted with a post-quantum age key. Its private half is locked by a passphrase only you know."
            class="flex flex-col gap-4"
        >
            {#if saved.encryption.configured}
                <div class="flex flex-wrap items-center gap-3 rounded-lg border border-background-200 p-3">
                    <Icon icon="shield-lock" class="text-lg text-success dark:text-emerald-300" />
                    <div class="flex min-w-0 flex-col">
                        <span class="text-sm">Passphrase set</span>
                        <span class="truncate font-mono text-xs text-muted">
                            Key {saved.encryption.fingerprint}
                        </span>
                    </div>
                    <Badge tone="success" class="ml-auto">ML-KEM-768 + X25519</Badge>
                </div>

                <div class="flex flex-wrap items-center gap-2">
                    {#if canWrite}
                        <Button
                            type="button"
                            variant="secondary"
                            onclick={() => passphraseModal?.open()}
                        >
                            <Icon icon="key" />
                            Change passphrase
                        </Button>
                    {/if}
                    {#if canRestore}
                        <Button
                            type="button"
                            variant="secondary"
                            loading={downloading}
                            onclick={downloadKey}
                        >
                            <Icon icon="download" />
                            Download recovery key
                        </Button>
                    {/if}
                </div>

                <div class="flex flex-col gap-2">
                    <span class="text-xs text-muted select-none">
                        Restore without Star using the recovery key, the passphrase
                        and age 1.3 or newer
                    </span>
                    <div
                        class="flex items-center gap-2 rounded-md border border-background-200 bg-background px-3 py-2"
                    >
                        <code class="min-w-0 flex-1 overflow-x-auto font-mono text-xs whitespace-nowrap">
                            {offlineCommand}
                        </code>
                        <Copy content={offlineCommand} />
                    </div>
                </div>
            {:else}
                <Notice icon="lock-open" title="No passphrase is set yet.">
                    Star can't create backups until a passphrase is set. If this
                    storage already holds backups from another server, use the
                    same passphrase to connect to them.
                </Notice>
                {#if canWrite}
                    <div>
                        <Button type="button" onclick={() => passphraseModal?.open()}>
                            <Icon icon="key" />
                            Set passphrase
                        </Button>
                    </div>
                {/if}
            {/if}
        </Card>

        <Card
            title="Storage"
            icon="cloud"
            description="Any S3 compatible service works, such as AWS S3, Cloudflare R2, Backblaze B2 or MinIO."
            class="flex flex-col gap-4"
        >
            <Segmented
                bind:value={provider}
                label="Storage provider"
                options={[
                    { value: "disabled", label: "Off" },
                    { value: "s3", label: "S3" },
                ]}
            />

            {#if provider === "disabled"}
                <Notice icon="alert-triangle" title="Backups are turned off.">
                    Nothing is backed up until a storage provider is configured.
                </Notice>
            {:else}
                <div class="grid gap-4 sm:grid-cols-[1fr_10rem]">
                    <div class="grid gap-2">
                        <Label for="s3Endpoint" class="select-none">Endpoint</Label>
                        <Input
                            bind:value={endpoint}
                            id="s3Endpoint"
                            placeholder="Blank for AWS, or https://s3.example.com"
                            autocomplete="off"
                        />
                    </div>
                    <div class="grid gap-2">
                        <Label for="s3Region" class="select-none">Region</Label>
                        <Input
                            bind:value={region}
                            id="s3Region"
                            placeholder="us-east-1"
                            autocomplete="off"
                        />
                    </div>
                </div>
                <div class="grid gap-4 sm:grid-cols-2">
                    <div class="grid gap-2">
                        <Label for="s3Bucket" class="select-none">Bucket</Label>
                        <Input bind:value={bucket} id="s3Bucket" autocomplete="off" />
                    </div>
                    <div class="grid gap-2">
                        <Label for="s3Prefix" class="select-none">Prefix</Label>
                        <Input
                            bind:value={prefix}
                            id="s3Prefix"
                            placeholder="star/production"
                            autocomplete="off"
                        />
                    </div>
                </div>
                <div class="grid gap-4 sm:grid-cols-2">
                    <div class="grid gap-2">
                        <Label for="s3AccessKey" class="select-none">Access key</Label>
                        <Input bind:value={accessKey} id="s3AccessKey" autocomplete="off" />
                    </div>
                    <div class="grid gap-2">
                        <Label for="s3SecretKey" class="select-none">Secret key</Label>
                        <Input
                            bind:value={secretKey}
                            id="s3SecretKey"
                            type="password"
                            autocomplete="new-password"
                            placeholder={saved.has_s3_secret_key ? "Saved, leave blank to keep" : ""}
                        />
                    </div>
                </div>

                <CheckboxCard bind:checked={pathStyle} title="Use path-style addressing">
                    Puts the bucket in the path instead of the hostname. Most
                    self-hosted services such as MinIO need this.
                </CheckboxCard>

                <div class="flex flex-wrap items-center gap-3">
                    <Button
                        type="button"
                        variant="secondary"
                        loading={testing}
                        disabled={testing || storageIssue !== null}
                        onclick={test}
                    >
                        Test connection
                    </Button>
                    <span class="text-sm text-muted select-none">
                        Writes, reads and deletes a small test object using the
                        settings above
                    </span>
                </div>
            {/if}
        </Card>

        <Card
            title="Schedule & Retention"
            icon="calendar-time"
            description="Older backups are deleted after each successful backup. The newest backup is always kept."
            class="flex flex-col gap-4"
        >
            <div class="grid gap-2 sm:max-w-1/2">
                <Label for="backupSchedule" class="select-none">Frequency</Label>
                <Select
                    bind:value={schedule}
                    id="backupSchedule"
                    options={SCHEDULE_OPTIONS}
                    disabled={!canWrite}
                />
            </div>
            <div class="grid gap-4 sm:grid-cols-2">
                <NumberField
                    bind:value={retentionCount}
                    id="retentionCount"
                    label="Backups to keep (0 for unlimited)"
                    min={0}
                    max={1000}
                />
                <NumberField
                    bind:value={retentionDays}
                    id="retentionDays"
                    label="Delete after days (0 for never)"
                    min={0}
                    max={3650}
                />
            </div>
        </Card>
    </SettingsForm>

    <PassphraseModal
        bind:this={passphraseModal}
        configured={saved.encryption.configured}
        onsaved={passphraseSaved}
    />
{:else}
    <Card class="py-10 text-center text-sm text-muted">Loading backup settings...</Card>
{/if}

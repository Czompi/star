import type { BadgeTone } from "@/components/badge.svelte";
import type { SelectOption } from "@/components/select.svelte";
import type { BackupJob, BackupStatus, BackupTrigger } from "@/star";

export const BACKUP_STATUS_TONES: Record<BackupStatus, BadgeTone> = {
  running: "info",
  succeeded: "success",
  failed: "danger",
};

export const BACKUP_STATUS_LABELS: Record<BackupStatus, string> = {
  running: "Running",
  succeeded: "Succeeded",
  failed: "Failed",
};

export const BACKUP_STATUS_ICONS: Record<BackupStatus, string> = {
  running: "loader-2",
  succeeded: "circle-check",
  failed: "alert-circle",
};

export const BACKUP_TRIGGER_LABELS: Record<BackupTrigger, string> = {
  schedule: "Scheduled",
  manual: "Manual",
  pre_restore: "Before restore",
  imported: "Imported",
};

export const SCHEDULE_OPTIONS: SelectOption<string>[] = [
  { value: "0", label: "Manual only", hint: "no schedule" },
  { value: "1", label: "Every hour" },
  { value: "6", label: "Every 6 hours" },
  { value: "12", label: "Every 12 hours" },
  { value: "24", label: "Daily" },
  { value: "48", label: "Every 2 days" },
  { value: "168", label: "Weekly" },
];

export const describeSchedule = (hours: number): string => {
  const option = SCHEDULE_OPTIONS.find((it) => it.value === String(hours));
  if (option) return option.label;

  return `Every ${hours} hours`;
};

export const jobLabel = (job: BackupJob): string => {
  if (job.kind === "restore") return "Restore";
  return `${BACKUP_TRIGGER_LABELS[job.trigger]} backup`;
};

export const formatBytes = (bytes: number): string => {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;

  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }

  const digits = unit === 0 || value >= 100 ? 0 : 1;
  return `${value.toFixed(digits)} ${units[unit]}`;
};

export const jobDuration = (job: BackupJob): string | null => {
  if (!job.finished_at) return null;

  const seconds = Math.max(
    0,
    Math.round(
      (Date.parse(job.finished_at) - Date.parse(job.started_at)) / 1000,
    ),
  );

  if (seconds < 1) return "<1s";
  if (seconds < 60) return `${seconds}s`;

  const minutes = Math.floor(seconds / 60);
  return `${minutes}m ${seconds % 60}s`;
};

export function confirmBulkDeletion(count: number, entries: string) {
  if (
    !confirm(
      `Permanently delete ${count} selected ${entries} and their dependent data? This cannot be undone.`,
    )
  )
    return false;
  return (
    prompt(`To delete ${count} selected ${entries}, type DELETE.`) === "DELETE"
  );
}

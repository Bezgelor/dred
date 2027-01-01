// Elapsed minutes and hours, then calendar days in the player's time zone.
export function relativeCheck(at: number, now: number): string {
  const minutes = Math.floor((now - at) / 60000);
  if (minutes < 1) return "Just now";
  if (minutes < 60) return `${minutes} min ago`;
  const day = (d: Date) => Date.UTC(d.getFullYear(), d.getMonth(), d.getDate());
  const days = (day(new Date(now)) - day(new Date(at))) / 86400000;
  if (!days) return `${Math.floor(minutes / 60)} hr ago`;
  return days === 1 ? "Yesterday" : `${days} days ago`;
}

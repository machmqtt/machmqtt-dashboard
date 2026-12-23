/** Marks a broker that has cut itself off from the other brokers. */
export function FencedBadge() {
  return (
    <span className="shrink-0 text-xs font-medium text-red-700 bg-red-100 dark:bg-red-900/40 dark:text-red-300 rounded px-2 py-0.5" title="Cut off from the other brokers: it has disconnected its clients and refuses new ones until NATS is back">
      Fenced
    </span>
  )
}

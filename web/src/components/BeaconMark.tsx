export function BeaconMark({ size = 28 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 32 32"
      fill="none"
      aria-hidden="true"
      className="shrink-0"
    >
      <circle cx="16" cy="16" r="14" fill="var(--f-amber-bg)" />
      <circle cx="16" cy="16" r="6" fill="var(--f-amber)" />
      <path
        d="M16 4v4M16 24v4M4 16h4M24 16h4"
        stroke="var(--f-amber)"
        strokeWidth="2.2"
        strokeLinecap="round"
      />
    </svg>
  );
}

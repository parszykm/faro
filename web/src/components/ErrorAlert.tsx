export function ErrorAlert({ message }: { message: string }) {
  return (
    <div
      role="alert"
      className="rounded-xl border px-4 py-3 text-sm font-medium"
      style={{
        backgroundColor: "var(--f-coral-bg)",
        borderColor: "var(--f-coral-border)",
        color: "var(--f-coral)",
      }}
    >
      {message}
    </div>
  );
}

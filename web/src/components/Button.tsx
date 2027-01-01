import type { ButtonHTMLAttributes, CSSProperties } from "react";

const VARIANTS: Record<"primary" | "secondary" | "danger", CSSProperties> = {
  primary: {
    borderColor: "transparent",
    backgroundColor: "var(--f-amber)",
    color: "var(--f-on-amber)",
  },
  secondary: {
    borderColor: "var(--f-border)",
    backgroundColor: "var(--f-canvas)",
    color: "var(--f-text)",
  },
  danger: {
    borderColor: "var(--f-coral-border)",
    backgroundColor: "var(--f-coral-bg)",
    color: "var(--f-coral)",
  },
};

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: keyof typeof VARIANTS;
}

export function Button({
  variant = "secondary",
  type = "button",
  className = "",
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      className={`min-h-[44px] cursor-pointer rounded-xl border px-4 py-2.5 text-sm font-semibold transition-opacity hover:opacity-85 disabled:cursor-not-allowed disabled:opacity-60 ${className}`}
      style={VARIANTS[variant]}
      {...rest}
    />
  );
}

import { forwardRef, type ButtonHTMLAttributes } from "react";

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "primary" | "secondary" | "ghost" | "danger" | "icon" | "plain";
};

// Keep native button semantics, refs, and form submission behavior; own the visuals.
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { className = "", variant = className ? "plain" : "secondary", ...props },
  ref,
) {
  return <button ref={ref} className={`ui-button ui-button--${variant} ${className}`.trim()} {...props} />;
});

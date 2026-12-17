import { useId } from "react";
import { cn } from "@/lib/utils";

/**
 * UniDisk brand mark (docs/brand): a disk whose body is the letter U, with two
 * stacked lids (many accounts → one drive). Monochrome by default via
 * currentColor, so it themes like a Lucide icon. Pass `brand` for the
 * full-colour version.
 *
 *   <Logo className="h-6 w-6" />          // mono, inherits text colour
 *   <Logo className="h-6 w-6" brand />    // cyan lids
 *
 * This app is dark by default and switches with a `.light` class on <html>
 * (it never sets Tailwind's `dark` class), so the brand palette defaults to
 * the dark-background colours and uses the light-background ones under
 * `.light`.
 */
export function Logo({ className, brand = false }: { className?: string; brand?: boolean }) {
  const id = useId();
  const body = `${id}-b`;
  const lid = `${id}-l`;
  const lo = brand ? "fill-cyan-400 [.light_&]:fill-cyan-600" : "fill-current";
  const hi = brand ? "fill-cyan-200 [.light_&]:fill-cyan-400" : "fill-current";

  return (
    <svg viewBox="8 3.6 48 48" fill="none" className={cn("h-6 w-6", className)} aria-hidden="true">
      <defs>
        {/* thin knock-out gaps where the lids overlap */}
        <mask id={body} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
          <rect width="64" height="64" fill="#fff" />
          <ellipse cx="32" cy="21" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth={3} />
          <ellipse cx="32" cy="12.5" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth={3} />
        </mask>
        <mask id={lid} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
          <rect width="64" height="64" fill="#fff" />
          <ellipse cx="32" cy="12.5" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth={3} />
        </mask>
      </defs>
      <path
        d="M17.5 20V39a14.5 7 0 0 0 29 0V20"
        stroke="currentColor"
        strokeWidth={7.5}
        strokeLinecap="round"
        mask={`url(#${body})`}
      />
      <ellipse cx="32" cy="21" rx="18.25" ry="7" className={lo} mask={`url(#${lid})`} />
      <ellipse cx="32" cy="12.5" rx="18.25" ry="7" className={hi} />
    </svg>
  );
}

import { useId } from "react";
import { cn } from "@/lib/utils";

/**
 * Logo is the UniDisk mark (docs/brand): a disk with stacked platters, the
 * body forming a "U". It is drawn for the `bg-primary` tile it sits on in the
 * app, so its colours invert with the theme. The app is dark by default, where
 * primary is near-white, so the mark uses its on-light colours; under the
 * `.light` theme class primary is near-black and it switches to its on-dark
 * colours. Size it with a className, e.g. <Logo className="h-5 w-5" />.
 */
export function Logo({ className }: { className?: string }) {
  // Mask ids must be unique per instance; several logos can be on one page.
  const id = useId().replace(/:/g, "");
  const body = `ud-body-${id}`;
  const lower = `ud-lower-${id}`;
  return (
    <svg
      viewBox="8 3.6 48 48"
      className={cn("h-6 w-6", className)}
      aria-hidden="true"
    >
      <defs>
        {/* Cut the platters out of the body, and the top platter out of the lower one. */}
        <mask id={body} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
          <rect width="64" height="64" fill="#fff" />
          <ellipse cx="32" cy="21" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth="3" />
          <ellipse cx="32" cy="12.5" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth="3" />
        </mask>
        <mask id={lower} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
          <rect width="64" height="64" fill="#fff" />
          <ellipse cx="32" cy="12.5" rx="18.25" ry="7" fill="#000" stroke="#000" strokeWidth="3" />
        </mask>
      </defs>
      <path
        d="M17.5 20V39a14.5 7 0 0 0 29 0V20"
        fill="none"
        strokeWidth="7.5"
        strokeLinecap="round"
        mask={`url(#${body})`}
        className="stroke-[#09090b] [.light_&]:stroke-[#fafafa]"
      />
      <ellipse
        cx="32" cy="21" rx="18.25" ry="7"
        mask={`url(#${lower})`}
        className="fill-[#0891b2] [.light_&]:fill-[#22d3ee]"
      />
      <ellipse cx="32" cy="12.5" rx="18.25" ry="7" className="fill-[#22d3ee] [.light_&]:fill-[#a5f3fc]" />
    </svg>
  );
}

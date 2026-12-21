import * as React from "react";
import { cn } from "@/lib/utils";

interface ProgressProps extends React.HTMLAttributes<HTMLDivElement> {
  /** value is a percentage 0–100. */
  value?: number;
  /** indeterminate shows a moving highlight instead of a fill, for work
   *  that has started but not reported progress yet. */
  indeterminate?: boolean;
  /** indicatorClassName styles the fill (e.g. a status colour). */
  indicatorClassName?: string;
}

/** Progress is a lightweight determinate bar (no Radix dependency needed). */
const Progress = React.forwardRef<HTMLDivElement, ProgressProps>(
  ({ className, value = 0, indeterminate = false, indicatorClassName, ...props }, ref) => {
    const pct = Math.min(100, Math.max(0, value));
    return (
      <div
        ref={ref}
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={indeterminate ? undefined : Math.round(pct)}
        className={cn("relative h-2 w-full overflow-hidden rounded-full bg-secondary", className)}
        {...props}
      >
        {indeterminate ? (
          // Softer than a real fill, whatever colour is passed in.
          <div className={cn("animate-sweep absolute inset-y-0 w-2/5 rounded-full bg-primary opacity-60", indicatorClassName)} />
        ) : (
          <div
            className={cn(
              "h-full rounded-full bg-primary transition-[width] duration-500 ease-out",
              indicatorClassName,
            )}
            style={{ width: `${pct}%` }}
          />
        )}
      </div>
    );
  }
);
Progress.displayName = "Progress";

export { Progress };

"use client"

import {
  CircleCheckBig,
  CircleExclamationPoint,
  TriangleExclamationPoint,
  Info,
  LoaderCircleIcon,
} from "lucide-react"
import { Toaster as Sonner, type ToasterProps } from "sonner"

const Toaster = ({ ...props }: ToasterProps) => {
  return (
    <Sonner
      className="toaster group"
      icons={{
        success: <CircleCheckBig className="h-4 w-4 text-success" />,
        info: <Info className="h-4 w-4 text-info" />,
        warning: <TriangleExclamationPoint className="h-4 w-4 text-warning" />,
        error: <CircleExclamationPoint className="h-4 w-4 text-destructive" />,
        loading: <LoaderCircleIcon className="size-4 animate-spin" />,
      }}
      style={
        {
          "--normal-bg": "var(--popover)",
          "--normal-text": "var(--popover-foreground)",
          "--normal-border": "var(--border)",
          "--border-radius": "var(--radius)",
          // Rich-colour toasts keep Sonner's pale backgrounds but take their
          // text from the status tokens, which reach 4.5:1 on them (Sonner's
          // own greens, ambers and reds do not).
          "--success-text": "var(--success)",
          "--info-text": "var(--info)",
          "--warning-text": "var(--warning)",
          "--error-text": "var(--destructive)",
        } as React.CSSProperties
      }
      {...props}
    />
  )
}

export { Toaster }

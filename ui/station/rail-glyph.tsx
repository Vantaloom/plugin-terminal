"use client"

import * as React from "react"
import { cn } from "@vantaloom/ui/lib/utils"
import type { StatefulGlyphProps } from "@vantaloom/plugin-sdk/shared/sidebar-icons"

const TERMINAL_FRAME =
  "M6.1 4.6h11.8a2.6 2.6 0 0 1 2.6 2.6v9.6a2.6 2.6 0 0 1-2.6 2.6H6.1a2.6 2.6 0 0 1-2.6-2.6V7.2a2.6 2.6 0 0 1 2.6-2.6Z"
const TERMINAL_PROMPT = "M7.6 9.4l2.7 2.6-2.7 2.6M12.6 15h3.9"

/**
 * 终端：圆角方框里一个提示符。未选中态框和提示符是**一条路径**（颜色带透明度，分开画会在相交处叠深）；
 * 选中时框填实、提示符镂空。
 */
export function RailTerminalGlyph({ active = false, className }: StatefulGlyphProps) {
  const maskId = React.useId()
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cn("size-[18px] shrink-0", className)}
    >
      {active ? (
        <>
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path d={TERMINAL_PROMPT} stroke="black" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" />
            </mask>
          </defs>
          <path
            d={TERMINAL_FRAME}
            fill="currentColor"
            stroke="currentColor"
            strokeWidth={0.45}
            strokeLinejoin="round"
            mask={`url(#${maskId})`}
          />
        </>
      ) : (
        <path
          d={TERMINAL_FRAME + TERMINAL_PROMPT}
          stroke="currentColor"
          strokeWidth={1.75}
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      )}
    </svg>
  )
}

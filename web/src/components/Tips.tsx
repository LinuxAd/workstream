import { useEffect, useRef, useState } from "react";

/** Help shown when the pointer rests on a control, or the keyboard reaches it. */
export const tip = (text: string | undefined) => (text ? { "data-tip": text, "aria-description": text } : {});

/** Draws the help for whichever control has the pointer. One is enough for the whole app. */
export function Tips() {
  const [target, setTarget] = useState<HTMLElement | null>(null);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let timer = 0;
    let over: HTMLElement | null = null;
    let used: HTMLElement | null = null; // just clicked or typed in, so its help is not wanted
    let usedAt = 0;
    const show = (el: HTMLElement | null, delay: number) => {
      if (el === over) return;
      over = el;
      clearTimeout(timer);
      setTarget(null);
      // A button that shows a spinner when clicked looks like the pointer coming back.
      if (el && el === used && Date.now() - usedAt < 1500) return;
      if (el) timer = window.setTimeout(() => el.isConnected && setTarget(el), delay);
    };
    const find = (e: Event) => (e.target instanceof Element ? e.target.closest<HTMLElement>("[data-tip]") : null);
    const enter = (e: Event) => show(find(e), 450);
    const focus = (e: Event) => {
      // Not for text boxes, where it would cover what is being typed.
      const el = e.target as Element;
      if (el.matches("button:focus-visible, a:focus-visible")) show(find(e), 450);
    };
    const leave = () => show(null, 0);
    const dismiss = () => {
      [used, usedAt] = [over, Date.now()];
      clearTimeout(timer);
      setTarget(null);
    };
    const on: [string, (e: Event) => void][] = [["pointerover", enter], ["focusin", focus], ["focusout", leave], ["pointerdown", dismiss], ["keydown", dismiss], ["scroll", dismiss]];
    on.forEach(([type, fn]) => document.addEventListener(type, fn, true));
    document.documentElement.addEventListener("pointerleave", leave);
    return () => {
      clearTimeout(timer);
      on.forEach(([type, fn]) => document.removeEventListener(type, fn, true));
      document.documentElement.removeEventListener("pointerleave", leave);
    };
  }, []);

  useEffect(() => {
    const box = ref.current;
    if (!box || !target) return;
    box.showPopover(); // the top layer, so it also shows over dialogs
    const t = target.getBoundingClientRect();
    const b = box.getBoundingClientRect();
    const above = t.top - b.height - 8;
    box.style.top = `${above >= 8 ? above : t.bottom + 8}px`;
    box.style.left = `${Math.max(8, Math.min(t.left + Math.min(t.width, 320) / 2 - b.width / 2, window.innerWidth - b.width - 8))}px`;
  }, [target]);

  return (
    target && (
      <div ref={ref} className="tip" popover="manual" aria-hidden>
        {target.dataset.tip}
      </div>
    )
  );
}

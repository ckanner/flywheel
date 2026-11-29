import { type UIEvent, useCallback, useEffect, useRef, useState } from 'react';

const BOTTOM_THRESHOLD_PX = 64;
const ACTIVE_VIEWPORT_MARGIN_PX = 16;

export type ScrollJumpDirection = 'up' | 'down' | null;

export interface SmartAutoScrollOptions {
  /**
   * Optional CSS selector for the active focal node inside the scroll container
   * (e.g. `[data-fw-active-focus="true"]`). When matched, the hook tracks whether
   * that active node is visible instead of naively scrolling past it to pending
   * future roadmap placeholders at the bottom of the stream.
   */
  activeTargetSelector?: string;
}

function findActiveTarget(container: HTMLElement | null, selector?: string): HTMLElement | null {
  if (!container || !selector) return null;
  const matches = container.querySelectorAll<HTMLElement>(selector);
  return matches.length > 0 ? matches[matches.length - 1]! : null;
}

function computeTargetJumpDirection(container: HTMLElement, target: HTMLElement | null): ScrollJumpDirection {
  if (target && typeof target.getBoundingClientRect === 'function' && typeof container.getBoundingClientRect === 'function') {
    const cRect = container.getBoundingClientRect();
    const tRect = target.getBoundingClientRect();
    if (cRect.height > 0 && tRect.height > 0) {
      if (tRect.bottom < cRect.top + ACTIVE_VIEWPORT_MARGIN_PX) return 'up';
      if (tRect.top > cRect.bottom - ACTIVE_VIEWPORT_MARGIN_PX) return 'down';
      return null;
    }
  }
  const distance = container.scrollHeight - container.scrollTop - container.clientHeight;
  const nearBottom = distance <= BOTTOM_THRESHOLD_PX;
  return !nearBottom && container.scrollHeight > container.clientHeight + 120 ? 'down' : null;
}

/**
 * Chat-grade auto-scroll hook for main stream and node sub-session views:
 * - When `activeTargetSelector` matches an active focal node (running card or
 *   awaiting-human triage card), keeps that focal node in view and only shows
 *   the floating jump button (`up` or `down`) when the focal node scrolls out
 *   of the viewport.
 * - Otherwise falls back to bottom-tracking for pure chat/trace views.
 */
export function useSmartAutoScroll(
  resetKey: string,
  contentKey: string,
  options?: SmartAutoScrollOptions,
) {
  const activeTargetSelector = options?.activeTargetSelector;
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const stickToTargetRef = useRef(true);
  const programmaticRef = useRef(false);
  const programmaticTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [jumpDirection, setJumpDirection] = useState<ScrollJumpDirection>(null);

  const computeScrollTopForTarget = useCallback((el: HTMLElement): number => {
    const target = findActiveTarget(el, activeTargetSelector);
    if (target && typeof target.getBoundingClientRect === 'function' && typeof el.getBoundingClientRect === 'function') {
      const cRect = el.getBoundingClientRect();
      const tRect = target.getBoundingClientRect();
      if (cRect.height > 0 && tRect.height > 0) {
        const centered =
          tRect.top - cRect.top + el.scrollTop - Math.max(0, (el.clientHeight - tRect.height) / 2);
        return Math.max(0, Math.min(el.scrollHeight, centered));
      }
    }
    return el.scrollHeight;
  }, [activeTargetSelector]);

  const performScroll = useCallback((behavior: ScrollBehavior = 'auto') => {
    const el = scrollRef.current;
    if (!el) return;
    if (programmaticTimerRef.current) {
      clearTimeout(programmaticTimerRef.current);
      programmaticTimerRef.current = null;
    }
    const nextTop = computeScrollTopForTarget(el);
    programmaticRef.current = true;
    if (behavior === 'smooth' && typeof el.scrollTo === 'function') {
      el.scrollTo({ top: nextTop, behavior: 'smooth' });
      programmaticTimerRef.current = setTimeout(() => {
        programmaticRef.current = false;
        programmaticTimerRef.current = null;
      }, 650);
      return;
    }
    el.scrollTop = nextTop;
    if (typeof requestAnimationFrame === 'function') {
      requestAnimationFrame(() => {
        programmaticRef.current = false;
      });
    } else {
      programmaticRef.current = false;
    }
  }, [computeScrollTopForTarget]);

  const syncJumpIndicator = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const target = findActiveTarget(el, activeTargetSelector);
    setJumpDirection(computeTargetJumpDirection(el, target));
  }, [activeTargetSelector]);

  useEffect(() => {
    return () => {
      if (programmaticTimerRef.current) clearTimeout(programmaticTimerRef.current);
    };
  }, []);

  const scrollToBottom = useCallback(
    (behavior: ScrollBehavior = 'smooth') => {
      stickToTargetRef.current = true;
      setJumpDirection(null);
      performScroll(behavior);
    },
    [performScroll],
  );

  // Reset stickiness and jump straight to active target (or bottom) whenever switching task/view/node/round.
  useEffect(() => {
    stickToTargetRef.current = true;
    setJumpDirection(null);
    performScroll('auto');
    if (typeof requestAnimationFrame !== 'function') return;
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      if (stickToTargetRef.current) performScroll('auto');
      raf2 = requestAnimationFrame(() => {
        if (stickToTargetRef.current) performScroll('auto');
      });
    });
    return () => {
      cancelAnimationFrame(raf1);
      if (raf2) cancelAnimationFrame(raf2);
    };
  }, [resetKey, performScroll]);

  // Keep pinned to active target / latest message while content updates (async trace load / live stream).
  useEffect(() => {
    if (!stickToTargetRef.current) {
      syncJumpIndicator();
      return;
    }
    if (typeof requestAnimationFrame !== 'function') {
      performScroll('auto');
      return;
    }
    const raf = requestAnimationFrame(() => {
      if (stickToTargetRef.current) {
        performScroll('auto');
      } else {
        syncJumpIndicator();
      }
    });
    return () => cancelAnimationFrame(raf);
  }, [contentKey, performScroll, syncJumpIndicator]);

  // Also follow late layout growth (images, async markdown, expanded frames) while pinned.
  useEffect(() => {
    const el = scrollRef.current;
    const inner = el?.firstElementChild;
    if (!el || !inner || typeof ResizeObserver !== 'function') return;
    const ro = new ResizeObserver(() => {
      if (stickToTargetRef.current) {
        performScroll('auto');
      } else {
        syncJumpIndicator();
      }
    });
    ro.observe(inner);
    return () => ro.disconnect();
  }, [resetKey, performScroll, syncJumpIndicator]);

  const handleScroll = useCallback((e: UIEvent<HTMLDivElement>) => {
    if (programmaticRef.current) return;
    const el = e.currentTarget;
    const target = findActiveTarget(el, activeTargetSelector);
    const dir = computeTargetJumpDirection(el, target);
    stickToTargetRef.current = dir === null;
    setJumpDirection(dir);
  }, [activeTargetSelector]);

  return {
    scrollRef,
    jumpDirection,
    showScrollToBottom: jumpDirection !== null,
    scrollToBottom,
    scrollToActive: scrollToBottom,
    handleScroll,
  };
}

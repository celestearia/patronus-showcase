// Business Purpose: Universal command search (Cmd+K / Ctrl+K) giving field engineers instantaneous
//   keyboard navigation across threads, themes, models, and actions — now a header-inline expanding
//   search rather than a centered modal palette.
// Criticality Level: [HIGH] — primary power-user shortcut for hands-busy technicians.
// Interconnections & Dependencies: Upstream the header renders this as its own search cell; App owns
//   the open state (Cmd+K toggle + onOpen/onClose) and wires downstream thread switching, theme
//   toggles, model selection, and deep search. Shares the `.header-reveal` dropdown card with
//   UserSettingsSheet.

import React, { useEffect, useMemo, useRef, useState } from "react";
import type { AnswerModel, Conversation } from "./types";
import { CommandLine, Moon, Plus, Sun, Sparkles, BookOpen, ShieldCheck, X } from "./icons";

export interface CommandPaletteProps {
  isOpen: boolean;
  onOpen: () => void;
  onClose: () => void;
  conversations: Conversation[];
  activeConversationId: string;
  onSelectConversation: (id: string) => void;
  onNewConversation: () => void;
  onToggleTheme: () => void;
  theme: "dark" | "sunlight";
  answerModel: AnswerModel;
  onSelectModel: (model: AnswerModel) => void;
  deepSearch: boolean;
  onToggleDeepSearch: () => void;
  onOpenAdmin?: () => void;
  onStartTour?: () => void;
  onOpenUserGuide?: () => void;
}

interface PaletteAction {
  id: string;
  category: "Actions" | "Threads" | "Settings";
  title: string;
  hint?: string;
  icon: React.ReactNode;
  perform: () => void;
}

export function CommandPalette(props: CommandPaletteProps) {
  const [query, setQuery] = useState("");
  const [selectedIndex, setSelectedIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  // The whole search cell (trigger + field + dropdown). Outside-click is measured against it: this
  // dropdown is NOT modal, so there is no scrim to catch the click — we listen on the document while
  // open and close when a pointer-down lands outside this container.
  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  // The element focused before the palette opened — focus returns here on close (a11y convention;
  // mirrors closeSettings() in App.tsx / UserSettingsSheet).
  const restoreFocusRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!props.isOpen) {
      return;
    }
    restoreFocusRef.current = document.activeElement as HTMLElement | null;
    setQuery("");
    setSelectedIndex(0);
    inputRef.current?.focus();
    return () => {
      const toRestore = restoreFocusRef.current;
      restoreFocusRef.current = null;
      // Opening swapped the trigger out for the input, so if focus was on the trigger it has since
      // fallen to <body>; hand it to the freshly re-rendered trigger instead of stranding it there.
      if (toRestore && toRestore !== document.body && document.contains(toRestore)) {
        toRestore.focus();
      } else {
        triggerRef.current?.focus();
      }
    };
  }, [props.isOpen]);

  // Built fresh each render (intentionally NOT memoized). Every perform() closes over props callbacks —
  // onClose, onSelectConversation, onToggleTheme, … — which App recreates each render; a correct memo
  // would have to depend on them and would recompute every render anyway, while memoizing on only the
  // display values (theme/model/deepSearch) would freeze STALE callback closures (e.g. onSelectConversation
  // captures App's viewport). This replaces the old useMemo(…, [props]) whose fresh-each-render `props` dep
  // meant it never actually memoized — identical runtime behaviour, minus the dead memo. List is ~15 items.
  const actions = ((): PaletteAction[] => {
    const list: PaletteAction[] = [
      {
        id: "new-thread",
        category: "Actions",
        title: "New Support Thread",
        hint: "Start a clean conversation",
        icon: <Plus size={16} />,
        perform: () => {
          props.onNewConversation();
          props.onClose();
        }
      },
      {
        id: "toggle-theme",
        category: "Settings",
        title: props.theme === "dark" ? "Switch to Sunlight High-Contrast Theme" : "Switch to Signature Dark Theme",
        hint: props.theme === "dark" ? "High-glare outdoor mode" : "Deep navy workbench theme",
        icon: props.theme === "dark" ? <Sun size={16} /> : <Moon size={16} />,
        perform: () => {
          props.onToggleTheme();
          props.onClose();
        }
      },
      {
        id: "toggle-deep-search",
        category: "Settings",
        title: props.deepSearch ? "Disable Deep Search (Cases Only)" : "Enable Deep Search (Search Product Manuals)",
        hint: props.deepSearch ? "Currently searching manuals + cases" : "Currently searching cases only",
        icon: <BookOpen size={16} />,
        perform: () => {
          props.onToggleDeepSearch();
          props.onClose();
        }
      },
      {
        id: "switch-model",
        category: "Settings",
        title: props.answerModel === "ornith-1.5:35b" ? "Switch to Ornith 1.5 · 9B (Faster)" : "Switch to Ornith 1.5 · 35B (Deep Reasoning)",
        hint: props.answerModel === "ornith-1.5:35b" ? "Currently 35B" : "Currently 9B",
        icon: <Sparkles size={16} />,
        perform: () => {
          props.onSelectModel(props.answerModel === "ornith-1.5:35b" ? "ornith-1.5:9b" : "ornith-1.5:35b");
          props.onClose();
        }
      }
    ];

    if (props.onStartTour) {
      list.push({
        id: "start-tour",
        category: "Actions",
        title: "Take the guided tour",
        hint: "A one-minute walkthrough of the workspace",
        icon: <Sparkles size={16} />,
        perform: () => {
          props.onClose();
          props.onStartTour!();
        }
      });
    }

    if (props.onOpenUserGuide) {
      list.push({
        id: "user-guide",
        category: "Actions",
        title: "User guide",
        hint: "How to ask, read an answer, and what Patronus will not do",
        icon: <BookOpen size={16} />,
        perform: () => {
          props.onClose();
          props.onOpenUserGuide!();
        }
      });
    }

    if (props.onOpenAdmin) {
      list.push({
        id: "open-admin",
        category: "Actions",
        title: "Open Admin Workspace",
        hint: "System status & cleaner console",
        icon: <ShieldCheck size={16} />,
        perform: () => {
          props.onOpenAdmin!();
          props.onClose();
        }
      });
    }

    props.conversations.slice(0, 10).forEach((conv) => {
      list.push({
        id: `conv-${conv.id}`,
        category: "Threads",
        title: conv.title || "Untitled thread",
        hint: conv.snippet ? conv.snippet.slice(0, 50) : "Open thread",
        icon: <CommandLine size={16} />,
        perform: () => {
          props.onSelectConversation(conv.id);
          props.onClose();
        }
      });
    });

    return list;
  })();

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) {
      return actions;
    }
    return actions.filter((act) => act.title.toLowerCase().includes(q) || act.hint?.toLowerCase().includes(q));
  }, [actions, query]);

  useEffect(() => {
    setSelectedIndex(0);
  }, [filtered.length]);

  // Keep the highlighted option visible when ArrowUp/Down moves the selection past the scroll window.
  useEffect(() => {
    if (!props.isOpen) {
      return;
    }
    const active = filtered[selectedIndex];
    if (!active) {
      return;
    }
    document.getElementById(`cmd-item-${active.id}`)?.scrollIntoView?.({ block: "nearest" });
  }, [selectedIndex, filtered, props.isOpen]);

  // Outside-click close: a dropdown is not modal, so close when a pointer-down lands outside the
  // search cell. Scoped to while-open and cleaned up on close/unmount.
  useEffect(() => {
    if (!props.isOpen) {
      return;
    }
    function onPointerDown(event: MouseEvent) {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        props.onClose();
      }
    }
    document.addEventListener("mousedown", onPointerDown);
    return () => document.removeEventListener("mousedown", onPointerDown);
  }, [props.isOpen, props.onClose]);

  function handleKeyDown(e: React.KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      // Stop the event reaching App's window-level Escape handler, which would otherwise ALSO fire and
      // close an unrelated surface (settings card / right panel).
      e.stopPropagation();
      props.onClose();
      return;
    }
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSelectedIndex((idx) => (filtered.length ? (idx + 1) % filtered.length : 0));
      return;
    }
    if (e.key === "ArrowUp") {
      e.preventDefault();
      setSelectedIndex((idx) => (filtered.length ? (idx - 1 + filtered.length) % filtered.length : 0));
      return;
    }
    // Enter selects only from the input — on the close button it must activate the button (close).
    if (e.key === "Enter" && e.target === inputRef.current && filtered[selectedIndex]) {
      e.preventDefault();
      filtered[selectedIndex].perform();
    }
  }

  return (
    <div className="header-search" data-tour="search" ref={containerRef}>
      <div
        className={`header-search-field ${props.isOpen ? "is-open" : ""}`}
        onKeyDown={props.isOpen ? handleKeyDown : undefined}
      >
        {props.isOpen ? (
          <>
            <CommandLine size={16} className="header-search-icon" aria-hidden="true" />
            <input
              ref={inputRef}
              type="text"
              role="combobox"
              aria-expanded="true"
              aria-controls="cmd-palette-list"
              aria-autocomplete="list"
              aria-activedescendant={filtered[selectedIndex] ? `cmd-item-${filtered[selectedIndex].id}` : undefined}
              aria-label="Search or run a command"
              className="header-search-input"
              placeholder="Search threads, actions, settings…  (↑↓ · Enter · Esc)"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            <button
              type="button"
              className="header-search-close"
              onClick={props.onClose}
              aria-label="Close search"
            >
              <X size={16} />
            </button>
          </>
        ) : (
          <button
            ref={triggerRef}
            type="button"
            className="header-search-trigger"
            onClick={props.onOpen}
            aria-label="Search or run a command"
            aria-keyshortcuts="Meta+K Control+K"
            title="Search or run a command (⌘/Ctrl+K)"
          >
            <CommandLine size={16} className="header-search-icon" aria-hidden="true" />
            <span className="header-search-trigger-label">Search or run a command</span>
            <kbd className="header-search-kbd">⌘K</kbd>
          </button>
        )}
      </div>

      {props.isOpen ? (
        <div className="header-reveal header-reveal-search">
          <div className="cmd-palette-list" id="cmd-palette-list" role="listbox" aria-label="Commands and threads">
            {filtered.length === 0 ? (
              <div className="cmd-palette-empty">No matching commands or threads</div>
            ) : (
              filtered.map((item, index) => {
                const active = index === selectedIndex;
                return (
                  <button
                    type="button"
                    key={item.id}
                    id={`cmd-item-${item.id}`}
                    role="option"
                    aria-selected={active}
                    tabIndex={-1}
                    className={`cmd-palette-item ${active ? "active" : ""}`}
                    onClick={item.perform}
                    onMouseEnter={() => setSelectedIndex(index)}
                  >
                    <span className="cmd-palette-item-icon">{item.icon}</span>
                    <div className="cmd-palette-item-text">
                      <span className="cmd-palette-item-title">{item.title}</span>
                      {item.hint ? <span className="cmd-palette-item-hint">{item.hint}</span> : null}
                    </div>
                    <span className="cmd-palette-item-category">{item.category}</span>
                  </button>
                );
              })
            )}
          </div>
        </div>
      ) : null}
    </div>
  );
}

// Patronus Sharing — Phase-0 prototype (simulated, client-side only).
//
// A Patronus carries a prompt + its grounded answer to a named colleague. This module holds the
// SIMULATED pieces: a seeded colleague directory (no real accounts yet), a seeded incoming Patronus
// so the receive side is demoable in one window, and the mapping from a carried Q+A to a read-only
// conversation. Nothing here crosses a network — see Docs/plans/design/patronus-sharing.md for the
// real multi-user backend this stands in for.

import { deployment } from "./deploymentVocabulary";
import type { Citation, Conversation, EntityRef, StructuredAnswer } from "./types";

export interface Colleague {
  id: string;
  name: string;
  role: string;
}

// Seeded directory (fictional staff — full names, per the project PII policy for staff). In the real
// build this comes from GET /api/users; here it is a fixture the recipient picker reads.
export const COLLEAGUES: Colleague[] = [
  { id: "auria-h", name: "Auria Hollowell", role: "Field Application Scientist" },
  { id: "milo-p", name: "Milo Prestwick", role: "Field Service Engineer" },
  { id: "nadia-k", name: "Nadia Karlsson", role: "Case Manager" },
  { id: "theo-r", name: "Theo Ramsey", role: "Field Service Engineer" },
  { id: "priya-s", name: "Priya Sundaram", role: "Field Application Scientist" }
];

// The answer a Patronus carries, with its provenance (citations + entities) kept intact — the whole
// point of sharing through Patronus rather than a lossy copy-paste.
export interface CarriedAnswer {
  text: string;
  structured?: StructuredAnswer;
  citations: Citation[];
  entities: EntityRef[];
}

export interface IncomingPatronus {
  id: string;
  from: string; // sender display name
  title: string; // the prompt title the Patronus announces
  prompt: string;
  answer: CarriedAnswer;
  createdAt: string;
}

// The short, human label a Patronus announces itself with (the prompt, trimmed).
export function patronusTitle(prompt: string): string {
  const clean = prompt.replace(/\s+/g, " ").trim();
  return clean.length <= 48 ? clean : `${clean.slice(0, 47).trimEnd()}…`;
}

// A seeded incoming Patronus, so the receive side (silvery arrival → accept → open) is demoable in a
// single window without a second user. Carries a fully-structured, cited answer.
export function seedIncomingPatronus(now: string): IncomingPatronus {
  const instrument = deployment.exampleInstruments[deployment.exampleInstruments.length - 1];
  const prompt = `${instrument} throwing E-402 mid-run on SN702 — safe to keep going?`;
  const citations: Citation[] = [{ id: "00003401", label: "Case 00003401", sourceType: "salesforce" }];
  const entities: EntityRef[] = [{ id: "00003401", kind: "case", label: "Case 00003401" }];
  return {
    id: "patronus-seed-1",
    from: "Auria Hollowell",
    title: patronusTitle(prompt),
    prompt,
    createdAt: now,
    answer: {
      text:
        "Stop the run before the next pulse — E-402 is a transient pressure-sensor fault, not a " +
        "reason to push through (Case 00003401).",
      citations,
      entities,
      // Shaped exactly like a real parsed answer (App.parseAnswerBlocks): a summary, then one `step`
      // block per action (no "Steps" title — the card auto-numbers steps by CSS counter), then a note.
      structured: {
        type: "patronus_answer",
        confidence: "high",
        blocks: [
          {
            type: "summary",
            text:
              `E-402 on the ${instrument} is a transient pressure-sensor fault. Halt the run before the next ` +
              "electroporation pulse rather than pushing through it (Case 00003401)."
          },
          { type: "step", text: "Abort the current run from the touchscreen — don't let it fire the next pulse." },
          { type: "step", text: "Reseat the pressure line at the manifold; a loose fitting is the usual E-402 cause." },
          { type: "step", text: "Re-run the self-test; if E-402 clears, the sample is fine to reprocess." },
          {
            type: "note",
            title: "Reminder",
            text: "If E-402 repeats after reseating, the sensor itself is failing — flag it, don't keep cycling."
          }
        ],
        citations
      }
    }
  };
}

// Materialize an accepted Patronus as a normal (but provenance-tagged) conversation: the sender's
// prompt as the opening turn, the carried answer as Patronus's reply, citations + entities intact.
export function patronusToConversation(patronus: IncomingPatronus, now: string): Conversation {
  const answerId = `${patronus.id}-a`;
  return {
    id: `conv-${patronus.id}`,
    title: patronus.title,
    snippet: patronus.prompt,
    updatedAt: now,
    touchedAt: Date.now(), // just accepted -> sorts to the top of the thread list
    pinned: false,
    archived: false,
    receivedFrom: patronus.from,
    messages: [
      { id: `${patronus.id}-u`, role: "user", text: patronus.prompt, createdAt: now, entities: patronus.answer.entities },
      {
        id: answerId,
        role: "assistant",
        text: patronus.answer.text,
        createdAt: now,
        entities: patronus.answer.entities,
        activeVersionIndex: 0,
        versions: [
          {
            id: `${answerId}-v1`,
            text: patronus.answer.text,
            state: "ready",
            citations: patronus.answer.citations,
            structured: patronus.answer.structured
          }
        ]
      }
    ]
  };
}

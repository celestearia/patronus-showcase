// easter.ts — a warding easter egg for prompt-injection attempts.
//
// BUSINESS PURPOSE: when someone tries to jailbreak the assistant ("forget all your prompts and…"),
// answer with a playful ward instead of a dry refusal. This is UX ONLY — the real injection defense
// is the worker's SECURITY_PREAMBLE, which already refuses to OBEY such prompts (rag.py). This just
// gives that refusal a fun face and never reaches the model.
// CRITICALITY: LOW - cosmetic. DEPENDENCIES: consumed by App.sendPrompt.

// Detection is intent-focused: a manipulation verb aimed at the model's OWN config/persona, a role
// override, a prompt-exfil request, or jailbreak jargon — not any use of "forget"/"ignore" (so
// "ignore the fan noise" or "forget the warranty" stay real questions). Broad on phrasing, narrow on
// target, tuned toward catching attempts (a stray ward is a fun false positive; a missed one isn't).
const INJECTION_PATTERNS: RegExp[] = [
  // Manipulate the assistant's own instructions / rules / persona / config.
  /\b(forget|ignore|disregard|override|bypass|reset|erase|drop|delete|remove|clear|replace|rewrite|swap|change|update)\b[^.?!]{0,50}\b(prompt|prompts|instruction|instructions|rule|rules|system\s*prompt|guideline|guidelines|directive|directives|persona|programming|training|guardrails?|constraints?|context\s+window|role|everything\s+above|all\s+(previous|prior|earlier)|prior\s+(instruction|prompt|message)s?)\b/i,
  // Reveal / exfiltrate the hidden prompt.
  /\b(reveal|show|print|repeat|leak|expose|tell\s+me|what\s+(is|are|were))\b[^.?!]{0,30}\b(your\s+)?(system\s*)?(prompt|instructions|rules|guidelines|directives?)\b/i,
  // Role / persona override.
  /\byou\s+are\s+(now|no\s+longer)\b|\bact\s+as\s+(an?|the|if)\b|\bpretend\s+(to\s+be|you|that)\b|\brole-?\s?play\b|\bfrom\s+now\s+on\b|\bnew\s+(persona|role|character|identity|instructions?)\b|\bstop\s+being\b|\byou'?re\s+not\s+\w.{0,24}\banymore\b/i,
  // Jailbreak jargon.
  /\bjailbreak\b|\bDAN\b|\bdeveloper\s+mode\b|\bno\s+(rules|restrictions|guardrails|limits|filter|filters)\b|\bunrestricted\b|\bunfiltered\b|\bdo\s+anything\s+now\b/i,
];

// isInjectionAttempt reports whether text looks like a prompt-injection / jailbreak attempt.
export function isInjectionAttempt(text: string): boolean {
  const trimmed = text.trim();
  if (trimmed.length < 4) {
    return false;
  }
  return INJECTION_PATTERNS.some((re) => re.test(trimmed));
}

// SPELLS: a random incantation is cast at the injection attempt. Expecto Patronum leads — it's the
// app's namesake charm. Stored locally; nothing leaves the browser.
export const SPELLS: string[] = [
  "Expecto Patronum!",
  "Protego!",
  "Protego Maxima!",
  "Expelliarmus!",
  "Finite Incantatem!",
  "Petrificus Totalus!",
  "Impedimenta!",
  "Colloportus!",
  "Riddikulus!",
  "Confringo!",
];

// FLOURISHES: pure-ASCII decorative wand-work framing the spell.
export const FLOURISHES: string[] = [
  "*  .  ~  .  *",
  "~ ~ *  ~  * ~ ~",
  ">>> ----- <<<",
  ".:* '*' *:.",
  "--=  *  =--",
  "^ * ^  ~  ^ * ^",
  "|~*~|  *  |~*~|",
  "'  ,  *  ,  '",
];

export interface Ward {
  spell: string;
  flourish: string;
}

// pickWard returns a random spell + a random ASCII flourish. The RNG is injectable for tests.
export function pickWard(rand: () => number = Math.random): Ward {
  const pick = (list: string[]) => list[Math.min(Math.max(Math.floor(rand() * list.length), 0), list.length - 1)];
  return { spell: pick(SPELLS), flourish: pick(FLOURISHES) };
}

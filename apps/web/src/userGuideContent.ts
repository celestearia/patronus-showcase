// The Field Service Engineer's guide — the SINGLE SOURCE for both renderings of it.
//
// BUSINESS PURPOSE: the guide is read in two places and must say the same thing in both. In the app it
// opens as a modal dialog (UserGuide.tsx) in the reader's own theme; on disk it ships as a standalone
// page (UserGuide/index.html) that opens from a file:// URL at a bench with no server and no network.
// That page is GENERATED from this module by scripts/build-userguide.mjs — do not hand-edit it. Keeping
// prose in two places is what UserGuide/README.md warned would drift, and it did: the length control was
// documented as "S / M / L" for weeks while the app shipped Brief / Standard / Verbose.
//
// CRITICALITY: MEDIUM — wrong product documentation sends an engineer down the wrong path on a live
// instrument. Every claim here must be checked against the code that implements it, and a feature that is
// a demo stub (the Session cache / Memory / Threads tabs, Patronus sharing) is NOT documented as working.
//
// DEPENDENCIES: exactly one — ./deploymentVocabulary.ts, which is GENERATED from the authored data in
// pkg/deployment and pkg/taxonomy. No React and nothing from node_modules, because Node imports this file
// directly (native type stripping) to build the static page, so anything non-portable here breaks that
// build. The one import carries the extension for the same reason: Node's ESM resolver requires it, and
// tsconfig enables allowImportingTsExtensions so tsc accepts it too.
//
// WHY AN IMPORT AT ALL: the guide named one customer's organisation and instruments in its prose and its
// example queries, so a second deployment had to be hand-edited here — in a document whose whole purpose
// is to be the single source. The words now come from the same place the personas and the taxonomy take
// them from.

import { deployment } from "./deploymentVocabulary.ts";

/** One piece of guide content. The renderers switch exhaustively on `kind`. */
export type GuideBlock =
  | { kind: "prose"; text: string }
  | { kind: "subheading"; text: string }
  | { kind: "list"; items: string[] }
  /** Verbatim things an engineer can type — rendered as quoted examples, not prose. */
  | { kind: "examples"; items: string[] }
  | { kind: "figure"; src: string; alt: string; caption?: string }
  | { kind: "table"; columns: string[]; rows: string[][] }
  /** A pulled-aside remark. `tone` picks the accent only; it never changes the words. */
  | { kind: "aside"; tone: "tip" | "caution" | "limit"; title: string; text: string }
  | { kind: "keys"; rows: Array<{ keys: string; does: string }> };

export interface GuideSection {
  /** Stable anchor + nav target. Changing one breaks saved links, so treat it as an API. */
  id: string;
  /** Short label for the contents rail. */
  nav: string;
  /** Full heading. */
  title: string;
  blocks: GuideBlock[];
}

// Shorthands for the prose below. The two instruments are POSITIONAL — the first and second shared-UI
// members of the deployment's family, whichever those happen to be — so an example query stays a REAL
// query without this document naming a model it has no business knowing.
const org = deployment.organisation;
const [firstInstrument, secondInstrument] = deployment.exampleInstruments;

export const guideTitle = "Answers from your own manuals and cases. On this machine.";

export const guideStandfirst =
  `Patronus reads the ${org.name} documents and past cases held on this machine and answers from them. ` +
  "It does not reach the internet, and it does not answer from memory — if the corpus does not cover " +
  "your question, it says so. This guide covers the workspace, the controls that change how a question " +
  "is answered, and the edges worth knowing before you trust it on a live instrument.";

export const guideSections: GuideSection[] = [
  {
    id: "first-minute",
    nav: "The first minute",
    title: "The first minute",
    blocks: [
      {
        kind: "prose",
        text:
          "The first time you open Patronus a short guided tour runs. It points at each control in turn " +
          "and says what it is for. It takes about a minute, and you can leave at any point with Esc or " +
          "Skip tour."
      },
      {
        kind: "figure",
        src: "screenshots/02-tour-welcome.jpg",
        alt: "The guided tour's opening step, centred over the Patronus workspace",
        caption:
          "The tour, step one. It does not come back once you have seen it. To replay it, press ⌘K and " +
          "choose Take the guided tour."
      },
      { kind: "prose", text: "If you skipped it, this is what you are looking at:" },
      {
        kind: "table",
        columns: ["Where", "What it is"],
        rows: [
          ["Top left", "The Patronus mark, and the connection pill beside it. Green means the local model is loaded and ready."],
          ["Left column", "Your threads. One per job."],
          ["Middle", "The thread itself, and the box you type into."],
          ["Right of centre", "Search and commands (⌘K)."],
          ["Top right", "Light/dark, the Admin workspace, and your profile."]
        ]
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Reopening this guide",
        text:
          "Click the Patronus mark at the top left at any time, or press ⌘K and choose User guide. It " +
          "opens over your work and closes with Esc; nothing you were doing is lost."
      }
    ]
  },
  {
    id: "asking",
    nav: "Asking a question",
    title: "Asking a question",
    blocks: [
      {
        kind: "prose",
        text:
          "Type the way you would talk to a colleague. You do not need keywords, error codes, or a " +
          "particular phrasing:"
      },
      {
        kind: "examples",
        items: [
          `no display on the ${firstInstrument} after a CMOS swap`,
          `how do I change the clock on a ${secondInstrument}`,
          "what does E-402 mean",
          "how do I avoid sample displacement on high-energy protocols"
        ]
      },
      {
        kind: "figure",
        src: "screenshots/03-tour-composer.jpg",
        alt: "The tour pointing at the composer, the box where questions are typed",
        caption:
          "The composer. Enter sends, Shift+Enter starts a new line. The chips on an empty thread are " +
          "examples — clicking one fills the box so you can edit it first."
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Worth doing",
        text:
          `Give it the instrument if you know it. “the ${firstInstrument} won't boot” gets a better answer than ` +
          "“it won't boot”, because Patronus can narrow to that instrument's documents instead of " +
          "stopping to ask you which one you mean."
      },
      {
        kind: "prose",
        text:
          "A question that is general on purpose — a technique rather than one instrument — is " +
          "answered as asked. Patronus only stops to ask which instrument when the documents it found " +
          "genuinely disagree across models."
      }
    ]
  },
  {
    id: "following-up",
    nav: "Following up",
    title: "Following up without repeating yourself",
    blocks: [
      {
        kind: "prose",
        text:
          "A thread is a conversation, not a series of unrelated searches. You can follow up the way you " +
          "would in person, and Patronus resolves what you are pointing at before it searches:"
      },
      {
        kind: "examples",
        items: [
          `and on a ${secondInstrument}?`,
          "what torque for that screw",
          "draft an email to the customer about the above"
        ]
      },
      {
        kind: "prose",
        text:
          "The follow-up is rewritten into a standalone question for the search, while the answer is still " +
          `written to what you actually asked. That is why “and on a ${secondInstrument}?” finds the ` +
          `${secondInstrument} document rather than searching for the words “and on a ${secondInstrument}”.`
      },
      {
        kind: "aside",
        tone: "caution",
        title: "“The above” means the last exchange",
        text:
          "It resolves against the exchange immediately before it, not the whole thread. If you want an " +
          "earlier topic, name it — a case number or an instrument in the prompt wins over position."
      },
      {
        kind: "prose",
        text:
          "Threads are saved on this machine and keep their history, so you can come back the next day and " +
          "carry on in the same one."
      }
    ]
  },
  {
    id: "reading",
    nav: "Reading an answer",
    title: "Reading an answer",
    blocks: [
      {
        kind: "figure",
        src: "screenshots/04-answer-and-canvas.jpg",
        alt: "A grounded answer with a tickable procedure checklist, beside the right-hand panel",
        caption:
          "An answer in full. Confidence badge beside the name, a tickable procedure, figures inline with " +
          "their step, and citations along the bottom."
      },
      { kind: "subheading", text: "The confidence badge" },
      {
        kind: "prose",
        text:
          "Next to the word Patronus. HIGH CONFIDENCE means the answer is well supported by the documents " +
          "behind it. A lower badge, or an outright refusal, means Patronus could not find enough to stand " +
          "on. Treat a refusal as information: it means the corpus does not cover this, not that you asked " +
          "badly."
      },
      { kind: "subheading", text: "The procedure checklist" },
      {
        kind: "prose",
        text:
          "When the answer is a procedure, the steps are tickable and the bar at the top tracks how far " +
          "through you are. It is there so you can put the tablet down, do the step, and pick up where you " +
          "left off. That matters when the procedure runs to fourteen steps and you are interrupted at six."
      },
      { kind: "subheading", text: "Figures and citations" },
      {
        kind: "prose",
        text:
          "Where the manual has a photograph or diagram for a step, it appears inline beneath that step. " +
          "Click to enlarge. Figures come from the document the answer is built on, and one that matches no " +
          "step is held back rather than guessed at — so a step with no picture means the manual has no " +
          "picture for it, not that one was lost."
      },
      {
        kind: "prose",
        text: "Along the bottom sits one citation chip per source used; those are covered next."
      },
      { kind: "subheading", text: "The reasoning, if you want it" },
      {
        kind: "prose",
        text:
          "Turn on Think under the box and the model's reasoning appears above the answer, collapsed. It is " +
          "worth a look when you want to see how it got there before acting on it."
      }
    ]
  },
  {
    id: "citations",
    nav: "Checking the source",
    title: "Checking where an answer came from",
    blocks: [
      { kind: "prose", text: "Every citation chip is clickable. Opening one shows you the source behind it." },
      {
        kind: "figure",
        src: "screenshots/05-citation-disclosure.jpg",
        alt: "The disclosure panel opened on a cited case, showing account, instrument and summary",
        caption:
          "A cited case, opened. For a case you get the account, instrument, summary and related cases; for " +
          "a document, the title and the section the answer drew on."
      },
      { kind: "prose", text: "Two buttons in that panel are worth knowing:" },
      {
        kind: "table",
        columns: ["Button", "What it does"],
        rows: [
          ["Ask within this case", "Narrows your next question to that case only."],
          ["Related case offers", "Jumps to a case covering the same fault on the same board."]
        ]
      },
      {
        kind: "aside",
        tone: "caution",
        title: "When to bother",
        text:
          "Any time the answer will cost money or downtime: an RMA, a part order, or a procedure on a live " +
          "instrument. The citation is how you check Patronus is reading the document you would have read."
      },
      {
        kind: "prose",
        text:
          "Check the revision while you are there. Patronus answers from the copy it was given; if that " +
          "copy is two revisions old, the citation is where you will see it."
      }
    ]
  },
  {
    id: "narrowing",
    nav: "Narrowing the search",
    title: "Narrowing to one case or document",
    blocks: [
      {
        kind: "prose",
        text:
          "Asking within a case or a document pins the next question to it. A chip appears in the composer " +
          "naming what you are scoped to, and the answers that follow come only from there."
      },
      {
        kind: "prose",
        text:
          "That is the tool for working a single case: open it from a citation, scope to it, and ask your way " +
          "through what was tried, what was replaced, and how it ended, without the rest of the corpus " +
          "crowding in."
      },
      {
        kind: "aside",
        tone: "caution",
        title: "Clear it when you are done",
        text:
          "The chip has an ×. While it is up, a question about something else is still being answered " +
          "from inside that one case — which is usually a refusal, and looks like Patronus has forgotten " +
          "what it knows."
      }
    ]
  },
  {
    id: "canvas",
    nav: "Canvas & Spotlight",
    title: "The Canvas and the Spotlight",
    blocks: [
      {
        kind: "prose",
        text:
          "When your question is about a physical part, the right-hand panel opens a Spotlight on it: that " +
          "part's figure from your manuals, with the part itself highlighted."
      },
      {
        kind: "figure",
        src: "screenshots/04-answer-and-canvas.jpg",
        alt: "The right-hand panel spotlighting the CMOS battery on a board photograph",
        caption:
          "A Spotlight. It shows what the component looks like and where it sits, so you are not hunting for " +
          "a coin cell on an unfamiliar board."
      },
      {
        kind: "aside",
        tone: "limit",
        title: "What it is not",
        text:
          "A photograph from a manual. Not a measured drawing of the instrument in front of you, and not a " +
          "wiring schematic — you cannot trace a circuit on it. Verify against the hardware before you " +
          "cut, unplug, or unscrew anything."
      },
      {
        kind: "prose",
        text:
          "The Canvas also opens on a table when the answer rests on one: a torque table, an alert-code " +
          "register, a reagent list. Those values are lifted from the source document, not retyped by the " +
          "model. Close it with the ×; it reopens on the next answer that has something to show."
      }
    ]
  },
  {
    id: "misses",
    nav: "When an answer misses",
    title: "When an answer misses",
    blocks: [
      {
        kind: "figure",
        src: "screenshots/07-tour-controls.jpg",
        alt: "The tour pointing at the controls beneath the composer",
        caption: "The controls under the box change how the next question is answered."
      },
      {
        kind: "table",
        columns: ["Control", "What it does", "When to reach for it"],
        rows: [
          [
            "Deep",
            "Searches the product manuals as well as past cases",
            "An answer says it only found cases, or you are asking about a procedure rather than a fault"
          ],
          [
            "Think",
            "Shows the model's reasoning above the answer",
            "You want to see how it got there before trusting it"
          ],
          [
            "9B / 35B",
            "Switches the answer model between Ornith 1.5 · 9B and 35B",
            "A thin answer on a hard question; the larger model is slower and more thorough"
          ],
          [
            "B / S / V",
            "Brief, Standard or Verbose — how long the answer should be",
            "You want the short version, or the full procedure"
          ]
        ]
      },
      {
        kind: "prose",
        text:
          "If an answer refuses because it only searched cases, Patronus offers a Search the product manuals " +
          "with Deep Search button underneath. One click re-asks with the wider scope."
      },
      {
        kind: "aside",
        tone: "tip",
        title: "If it asks which instrument",
        text:
          "It is because the documents it found disagree across models. Pick one and the answer follows " +
          "immediately, because it has already been prepared in the background while you read."
      },
      {
        kind: "prose",
        text:
          "If it still misses, try naming the part the way the manual does. Patronus matches your words " +
          "against the documents as written, so the manual's term for a component finds its procedure faster " +
          "than the one used on the bench."
      }
    ]
  },
  {
    id: "threads",
    nav: "Threads",
    title: "Threads, and getting back to old work",
    blocks: [
      {
        kind: "figure",
        src: "screenshots/08-tour-threads.jpg",
        alt: "The tour pointing at the conversations rail down the left side",
        caption:
          "One thread per job. They are saved on this machine and survive a reload, a closed browser, or a " +
          "restart."
      },
      {
        kind: "table",
        columns: ["Action", "How"],
        rows: [
          ["New thread", "The + above Chats, or ⌘K → New Support Thread"],
          ["Rename", "Click the thread's title"],
          ["Delete", "Click the bin, then click again to confirm. The two clicks are deliberate"],
          ["Find an old one", "⌘K searches every thread by title and content"],
          ["Old threads", "Archived rather than deleted; they come back, in full, when you open them"]
        ]
      },
      {
        kind: "prose",
        text:
          "Threads are held by the gateway on this machine, not by the browser, so clearing your browser or " +
          "opening Patronus from another window does not lose them."
      }
    ]
  },
  {
    id: "keyboard",
    nav: "Keyboard & access",
    title: "Working from the keyboard",
    blocks: [
      {
        kind: "figure",
        src: "screenshots/06-command-palette.jpg",
        alt: "The command palette open over the workspace, listing threads and settings",
        caption:
          "The command palette. ⌘K searches your threads and every setting at once. It is the fastest " +
          "way around Patronus without leaving the keyboard."
      },
      {
        kind: "keys",
        rows: [
          { keys: "⌘K / Ctrl+K", does: "Search and commands — threads, settings, the guided tour, this guide" },
          { keys: "Enter", does: "Send" },
          { keys: "Shift+Enter", does: "New line" },
          { keys: "↑ / ↓", does: "Step back and forward through the prompts you have already sent in this thread" },
          { keys: "Esc", does: "Close a panel or dialog, cancel prompt recall, or leave the tour" },
          { keys: "⌘⇧A / Ctrl+Shift+A", does: "The Admin workspace, if you have access" }
        ]
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Prompt recall",
        text:
          "↑ from an empty box brings back your last prompt, and again steps further back. ↓ comes " +
          "forward, and Esc puts back whatever you had typed before you started stepping. It is there for " +
          "re-asking with one word changed."
      },
      { kind: "subheading", text: "If you do not use a mouse" },
      {
        kind: "prose",
        text:
          "Every control is reachable with Tab and has a visible focus ring. Dialogs — this guide, the " +
          "command palette, settings — take focus when they open, keep Tab inside themselves while they " +
          "are up, close on Esc, and hand focus back to whatever opened them."
      },
      {
        kind: "prose",
        text:
          "Answers are announced once they finish rather than token by token, so a screen reader reads the " +
          "completed answer instead of a stream of fragments. Figures carry descriptions, and the procedure " +
          "checklist is a real list of real checkboxes."
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Reading under glare",
        text:
          "Sunlight mode is a high-contrast light theme for working outdoors or under bench lighting. The " +
          "sun/moon button at the top right switches it, and ⌘K will too. If you have set a reduced-motion " +
          "preference on your machine, Patronus respects it and stops animating."
      }
    ]
  },
  {
    id: "email",
    nav: "Drafting an email",
    title: "Drafting an email to a customer",
    blocks: [
      { kind: "prose", text: "Ask for one in the same box — there is no mode to turn on:" },
      {
        kind: "examples",
        items: [
          `draft an email to the customer about the black-screen fault on their ${firstInstrument} and what happens next`,
          "write an email explaining how the CMOS battery replacement will go"
        ]
      },
      {
        kind: "prose",
        text:
          "You get an editable draft card: recipient, subject and body. Where the answer has a photograph " +
          "for a step, it is placed inline at that step, so the customer sees the picture next to the " +
          "instruction rather than a pile of attachments at the end."
      },
      {
        kind: "table",
        columns: ["On the card", "What it is for"],
        rows: [
          ["Edit", "Switches from the laid-out preview to the raw text, to change the wording"],
          ["Copy", "The text, without the figure markers — the pictures are a save-and-attach reference"],
          ["Open in Mail", "Hands the draft to your mail client. Patronus never sends anything itself"],
          ["Also available", "Figures from the same document that fitted no particular step"]
        ]
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Set your profile first",
        text:
          "Your profile is behind the avatar at the top right. Patronus signs drafts with your name and " +
          "role; without a profile it leaves a [Your name] placeholder for you to fill in."
      },
      {
        kind: "aside",
        tone: "limit",
        title: "What a draft will not do",
        text:
          "It will not hand the customer a service procedure. Opening an instrument is engineer's work, so a " +
          "draft describes the fault and says an engineer will carry it out. It also will not promise " +
          `anything on ${org.possessive} behalf — no visit, no date, no repair, no warranty cover. Where a next ` +
          "step is needed you get a bracketed placeholder to fill in yourself."
      },
      {
        kind: "aside",
        tone: "caution",
        title: "Before you send",
        text:
          "The draft is grounded in the same documents as the answer, but read it before you send it. It is " +
          "a starting point, not correspondence you should trust unread."
      }
    ]
  },
  {
    id: "profile",
    nav: "Your profile",
    title: "Your profile, and how drafts get signed",
    blocks: [
      {
        kind: "prose",
        text:
          "The avatar at the top right opens your settings. The Profile tab holds your name and role, and is " +
          "the one worth filling in: it is what signs an email draft, so setting it once stops every draft " +
          "coming out with a placeholder."
      },
      {
        kind: "prose",
        text:
          "It is stored on this machine with your threads. Patronus asks for it once, in a banner you can " +
          "dismiss, and does not ask again."
      }
    ]
  },
  {
    id: "runtime",
    nav: "Slow or offline",
    title: "When it is slow, or the pill is not green"
    ,
    blocks: [
      {
        kind: "prose",
        text:
          "The pill beside the Patronus mark is the local model. Green is loaded and ready. If it is not " +
          "green, the gateway or the model runtime on this machine is not up, and no answer will come — " +
          "it is a local problem, not a network one."
      },
      {
        kind: "table",
        columns: ["What you see", "What it usually means"],
        rows: [
          ["The pill is not green", "The local model runtime is not running. Patronus cannot answer until it is"],
          ["The first answer is slow", "The model is being loaded into memory. Later answers in the session are faster"],
          ["A long answer crawls", "The 35B model is thorough and slow. Switch to 9B for a quick look"],
          ["It stops mid-answer", "The Stop button cancels generation; the thread keeps what arrived"]
        ]
      },
      {
        kind: "aside",
        tone: "tip",
        title: "Nothing is waiting on a network",
        text:
          "Patronus runs on this machine. Slowness is this laptop thinking, not a connection — which also " +
          "means it works the same in a plant room with no signal."
      }
    ]
  },
  {
    id: "limits",
    nav: "What it will not do",
    title: "What Patronus will not do",
    blocks: [
      { kind: "prose", text: "Knowing the edges matters as much as knowing the features." },
      {
        kind: "list",
        items: [
          "It will not invent an answer. If the manuals and cases do not cover your question, it says so. " +
            "That is a designed behaviour, not a failure. A confident wrong procedure on a high-voltage " +
            "instrument is far worse than “I don't have that”.",
          "It only knows what it has been given. Patronus reads the corpus on this machine. A manual " +
            "revision that has not been ingested does not exist as far as it is concerned. If an answer " +
            "looks out of date, check the revision in the citation.",
          "It is not a substitute for the instrument in front of you. Figures show you where a part sits. " +
            "Values come from documents that may have been revised. Serial-specific configuration is not " +
            "something it can see.",
          "It answers you, not your customer. Patronus writes to the engineer, and the engineer does the " +
            "work. If you mention a customer, that is context about the fault — it will not tell you to " +
            "have them open the instrument, because only a field service engineer may do that.",
          `It cannot promise anything on ${org.possessive} behalf. No visit, no schedule, no repair, no warranty ` +
            `cover. If an answer ever appears to commit ${org.name} to something, it is flagged as a note and ` +
            "its confidence drops — treat it as wrong and confirm it yourself.",
          "It does not reach the internet. No cloud model, no telemetry, no customer data leaving the " +
            "machine. That is the point of it running locally."
        ]
      },
      { kind: "subheading", text: "If something looks wrong" },
      {
        kind: "prose",
        text: "Please report it. A wrong answer is worth more as a bug report than as a shrug."
      },
      {
        kind: "table",
        columns: ["What you saw", "What to note"],
        rows: [
          ["A wrong figure in the Spotlight", "The part, and the document title shown under the image"],
          ["An answer that contradicts a manual", "Open the citation and note which document it used"],
          ["A refusal on something you know is documented", "The question, and whether Deep was on"],
          ["A draft that promised something", "The sentence, verbatim — that one is a defect, not a setting"]
        ]
      },
      {
        kind: "prose",
        text:
          "The Admin workspace (top right, if you have access) shows corpus statistics and when documents " +
          "were last ingested, which is usually the first thing to check."
      }
    ]
  }
];

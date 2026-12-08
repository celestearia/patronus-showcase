import type { Conversation, DisclosureData } from "./types";

export const disclosures: Record<string, DisclosureData> = {
  "SN613": {
    id: "SN613",
    kind: "instrument",
    title: "Arbor Aspen - SN613",
    facts: [
      { label: "Installed", value: "2021-03-08" },
      { label: "Warranty", value: "Expired - 2024-03" },
      { label: "SW version", value: "v2.7.1" },
      { label: "Open cases", value: "2" }
    ],
    sections: [
      {
        title: "Open cases",
        rows: [
          { id: "case-3398", title: "No display after CMOS swap", meta: "Case 00003398", chip: "SBC-ASPEN-3" },
          { id: "case-3401", title: "Pressure sensor drift", meta: "Case 00003401", chip: "Aspen" }
        ]
      },
      {
        title: "Service history",
        rows: [
          { id: "visit-1", title: "Controller reseated during PM", meta: "2025-11-14", chip: "resolved" },
          { id: "visit-2", title: "SSD image refreshed", meta: "2024-09-02", chip: "image" }
        ]
      }
    ]
  },
  "00003398": {
    id: "00003398",
    kind: "case",
    title: "Case 00003398",
    facts: [
      { label: "Instrument", value: "SN613" },
      { label: "Opened", value: "2024-03-21" },
      { label: "Status", value: "Closed" },
      { label: "FAS", value: "Mika" }
    ],
    sections: [
      {
        title: "Suggested resolutions",
        rows: [
          { id: "res-1", title: "Reseat SBC and RTC header", meta: "Resolved original case", chip: "first" },
          { id: "res-2", title: "Reflash SSD image", meta: "Fallback after clean reseat", chip: "second" }
        ]
      },
      {
        title: "Related cases",
        rows: [
          { id: "00002891", title: "Optics offset drift post-firmware 2.4", meta: "Case 00002891", chip: "Aspen" },
          { id: "00003401", title: "Pressure sensor drift", meta: "Case 00003401", chip: "Ginkgo" }
        ]
      }
    ]
  },
  "00002891": {
    id: "00002891",
    kind: "case",
    title: "Case 00002891",
    facts: [
      { label: "Instrument", value: "Aspen SN613" },
      { label: "Opened", value: "2026-04-12" },
      { label: "Status", value: "Closed" },
      { label: "FAS", value: "Mika K." },
      { label: "Resolution", value: "EEPROM persistent" }
    ],
    sections: [
      {
        title: "Related cases",
        rows: [
          { id: "00003398", title: "No display after CMOS swap", meta: "Case 00003398", chip: "Aspen" },
          { id: "00003401", title: "Pressure sensor drift", meta: "Case 00003401", chip: "Ginkgo" }
        ]
      }
    ]
  },
  "doc:memo-17": {
    id: "doc:memo-17",
    kind: "document",
    title: "MEMO-17 Acme Parameters",
    confidentiality: "Internal",
    facts: [
      { label: "Document ID", value: "MEMO-17" },
      { label: "Type", value: "Technical Memorandum" },
      { label: "Status", value: "Approved" },
      { label: "Covers", value: "Acme Arbor Aspen board reseat, CMOS, and EEPROM parameters" }
    ],
    sections: [
      {
        title: "Related Case Offers",
        rows: [
          { id: "00002891", title: "Case 00002891", meta: "Optics offset drift post-firmware 2.4", chip: "Aspen" },
          { id: "00003398", title: "Case 00003398", meta: "No display after CMOS swap · Reseat board per MEMO-17", chip: "Aspen" }
        ]
      }
    ]
  },
  "MEMO-17": {
    id: "doc:memo-17",
    kind: "document",
    title: "MEMO-17 Acme Parameters",
    confidentiality: "Internal",
    facts: [
      { label: "Document ID", value: "MEMO-17" },
      { label: "Type", value: "Technical Memorandum" },
      { label: "Status", value: "Approved" },
      { label: "Covers", value: "Acme Arbor Aspen board reseat, CMOS, and EEPROM parameters" }
    ],
    sections: [
      {
        title: "Related Case Offers",
        rows: [
          { id: "00002891", title: "Case 00002891", meta: "Optics offset drift post-firmware 2.4", chip: "Aspen" },
          { id: "00003398", title: "Case 00003398", meta: "No display after CMOS swap · Reseat board per MEMO-17", chip: "Aspen" }
        ]
      }
    ]
  },
  // Fallback disclosure for the case a received Patronus (seedIncomingPatronus) references, so its case
  // link opens the panel even when the recipient's corpus has no live case for it. Kept consistent with
  // the carried answer (Ginkgo E-402 on SN702, pressure-sensor fault).
  "00003401": {
    id: "00003401",
    kind: "case",
    title: "Case 00003401",
    facts: [
      { label: "Instrument", value: "Ginkgo SN702" },
      { label: "Opened", value: "2024-05-08" },
      { label: "Status", value: "Open" },
      { label: "FAS", value: "Auria Hollowell" }
    ],
    sections: [
      {
        title: "Suggested resolutions",
        rows: [
          { id: "r3401-1", title: "Reseat the pressure line at the manifold", meta: "Usual E-402 cause", chip: "first" },
          { id: "r3401-2", title: "Replace the pressure sensor", meta: "If E-402 repeats after reseating", chip: "second" }
        ]
      },
      {
        title: "Related cases",
        rows: [
          { id: "00003398", title: "No display after CMOS swap", meta: "Case 00003398", chip: "Aspen" },
          { id: "00002891", title: "Optics offset drift post-firmware 2.4", meta: "Case 00002891", chip: "Aspen" }
        ]
      }
    ]
  },
  "SBC-ASPEN-3": {
    id: "SBC-ASPEN-3",
    kind: "part",
    title: "SBC board",
    trunkStock: { available: 2, location: "Van trunk", leadTimeDays: 3 },
    facts: [
      { label: "Part", value: "SBC-ASPEN-3" },
      { label: "Used in", value: "Arbor Aspen, Ginkgo" },
      { label: "In stock", value: "4" },
      { label: "Lead time", value: "3 days" }
    ],
    sections: [
      {
        title: "Where used",
        rows: [
          { id: "wu-1", title: "Reseat resolved no-display", meta: "Case 00003398", chip: "SN613" },
          { id: "wu-2", title: "Replacement after thermal failure", meta: "Case 00003211", chip: "Aspen" }
        ]
      }
    ]
  }
};

export const seededConversations: Conversation[] = [
  {
    id: "session-001",
    title: "SN613 no display",
    snippet: "CMOS swap, black screen, SBC board checks",
    updatedAt: "09:42",
    touchedAt: 3,
    pinned: false,
    archived: false,
    messages: [
      {
        id: "m-user-1",
        role: "user",
        text: "The Aspen on SN613 won't display after I swapped the CMOS battery. Power's on but the screen stays black. Where do I start?",
        createdAt: "09:40",
        entities: [
          { id: "SN613", kind: "instrument", label: "SN613" }
        ]
      },
      {
        id: "m-assistant-1",
        role: "assistant",
        text: "",
        createdAt: "09:41",
        activeVersionIndex: 0,
        entities: [
          { id: "SN613", kind: "instrument", label: "SN613" },
          { id: "SBC-ASPEN-3", kind: "part", label: "SBC board" },
          { id: "00003398", kind: "case", label: "Case 00003398" }
        ],
        versions: [
          {
            id: "answer-v1",
            state: "ready",
            text: "Power is alive but there's no display after the CMOS swap, which points at the SBC board rather than the touchscreen. Start at the board, not the panel.\n\nOn boot, check the SSD activity LED on serial SN613. If it flickers, the board is POSTing and the fault is downstream. If it stays dark, the SBC is not completing power-on.\n\nReseat the SBC before ordering a replacement. After a CMOS swap the usual cause is the board not fully re-seated or the RTC header left loose, so pull it, check the header, and refit firmly.\n\nOnly after those steps would I RMA the board. Warranty on this unit expired 2024-03, so a replacement is billable.",
            citations: [
              { id: "case-00003398", label: "Case 00003398", sourceType: "salesforce" },
              { id: "sheet-aspen-sbc", label: "Aspen SBC diagnostic sheet", sourceType: "sheet" }
            ]
          }
        ]
      }
    ]
  },
  {
    id: "session-002",
    title: "Pressure drift after PM",
    snippet: "Aspen pressure sensor delta after service",
    updatedAt: "Yesterday",
    touchedAt: 2,
    pinned: false,
    archived: false,
    messages: []
  },
  {
    id: "session-003",
    title: "Draft customer follow-up",
    snippet: "Warranty language and next steps",
    updatedAt: "Mon",
    touchedAt: 1,
    pinned: false,
    archived: false,
    messages: []
  }
];

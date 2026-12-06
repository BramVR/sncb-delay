import { addMonths } from "./time.ts";

// Rules as given in the maintainer's brief (2026-12), checked against the NL and EN pages in a browser on 2026-12-07.
// The site answers automated fetches with HTTP 403, so the CLI cannot re-fetch them.
export const COMPENSATION_URL_NL = "https://www.belgiantrain.be/nl/support/customer-service/compensation";
export const COMPENSATION_URL_EN = "https://www.belgiantrain.be/en/support/customer-service/compensation";
export const DELAY_CERTIFICATE_URL = "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate";

export const TICKET_TYPES = ["single", "return", "flex", "student-flex", "season"] as const;
export type TicketType = (typeof TICKET_TYPES)[number];

export type TrackId = "occasional-long-delay" | "frequent-delays";

export type TrackResult = {
  track: TrackId;
  reached: boolean | null;
  thresholdMinutes: number;
  rate: number;
  claimDeadline?: string;
  filingWindow?: { opens: string; closes: string; basis: string };
  conditions: string[];
  source: string;
  amountEur?: number | null;
  amountEurPerQualifyingDelay?: number | null;
};

type TrackRule = {
  thresholdMinutes: number;
  rate: number;
  conditions: string[];
  deadline(travelDate: string): Pick<TrackResult, "claimDeadline" | "filingWindow">;
  amount(priceEur: number, reached: boolean | null): Pick<TrackResult, "amountEur" | "amountEurPerQualifyingDelay">;
};

const round2 = (n: number) => Math.round(n * 100) / 100;

const TRACKS: Record<TrackId, TrackRule> = {
  "occasional-long-delay": {
    thresholdMinutes: 60,
    rate: 1,
    conditions: [
      "Delay of at least 60 minutes at the destination compared to the planned itinerary.",
      "100% of the value of the journey (price of the ticket for this journey).",
      "Ticket must be valid at the time of the delay.",
      "Not applicable if another train arriving with less than 60 minutes delay could be taken (fastest catchable alternative is already applied).",
      "Claim within 3 months of the travel date.",
    ],
    deadline: (travelDate) => ({ claimDeadline: addMonths(travelDate, 3) }),
    amount: (price, reached) => ({ amountEur: reached === null ? null : reached ? round2(price) : 0 }),
  },
  // NL page: "minstens 10 vertragingen van minimum 30 minuten" (preferred wording). The EN page says
  // "10 delays" without restating the 30-minute minimum there, and "more than 30 minutes" for the rate.
  "frequent-delays": {
    thresholdMinutes: 30,
    rate: 0.5,
    conditions: [
      "Season tickets only: at least 10 delays of minimum 30 minutes on the same route within 6 months.",
      "50% of the journey price per qualifying delay.",
      "File between 6 and 9 months after the first qualifying delay.",
      "A single check only tells whether this trip counts as one qualifying delay.",
    ],
    deadline: (travelDate) => ({
      filingWindow: {
        opens: addMonths(travelDate, 6),
        closes: addMonths(travelDate, 9),
        basis: "if this trip is the first qualifying delay",
      },
    }),
    amount: (price, reached) => ({
      amountEurPerQualifyingDelay: reached === null ? null : reached ? round2(price * 0.5) : 0,
    }),
  },
};

// Flex, half-time multi-tickets and Student Flex Trips are grouped with ordinary tickets.
const TICKET_TRACKS: Record<TicketType, TrackId[]> = {
  single: ["occasional-long-delay"],
  return: ["occasional-long-delay"],
  flex: ["occasional-long-delay"],
  "student-flex": ["occasional-long-delay"],
  season: ["occasional-long-delay", "frequent-delays"],
};

export function compensation(
  ticket: TicketType,
  delayMinutes: number | null,
  travelDate: string,
  priceEur?: number,
): { ticket: TicketType; tracks: TrackResult[] } {
  const tracks = TICKET_TRACKS[ticket].map((track): TrackResult => {
    const rule = TRACKS[track];
    const reached = delayMinutes === null ? null : delayMinutes >= rule.thresholdMinutes;
    return {
      track,
      reached,
      thresholdMinutes: rule.thresholdMinutes,
      rate: rule.rate,
      ...rule.deadline(travelDate),
      conditions: rule.conditions,
      source: COMPENSATION_URL_NL,
      ...(priceEur === undefined ? {} : rule.amount(priceEur, reached)),
    };
  });
  return { ticket, tracks };
}

export function trackRule(track: TrackId): { thresholdMinutes: number; rate: number; conditions: string[] } {
  const { thresholdMinutes, rate, conditions } = TRACKS[track];
  return { thresholdMinutes, rate, conditions };
}

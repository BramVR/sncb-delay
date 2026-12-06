export type ErrorCode =
  | "usage"
  | "input_error"
  | "invalid_actuals"
  | "invalid_check"
  | "no_matching_departure"
  | "ambiguous_departure"
  | "itinerary_unknown"
  | "irail_error"
  | "claim_not_eligible"
  | "invalid_data"
  | "not_published"
  | "download_error"
  | "store_error"
  | "unknown_station"
  | "ambiguous_station";

export class CliError extends Error {
  readonly code: ErrorCode;
  readonly exitCode: number;
  readonly details: Record<string, unknown> | undefined;

  constructor(code: ErrorCode, message: string, exitCode = 1, details?: Record<string, unknown>) {
    super(message);
    this.code = code;
    this.exitCode = exitCode;
    this.details = details;
  }
}

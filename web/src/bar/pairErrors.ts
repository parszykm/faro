import { ApiError } from "../api/client";
import type { MessageKey } from "../i18n/messages";

export function barPairErrorKey(err: unknown): MessageKey {
  if (err instanceof ApiError) {
    switch (err.status) {
      case 400:
        return "barPair.errorInvalidCode";
      case 404:
        return "barPair.errorExpired";
      case 429:
        return "barPair.errorTooManyAttempts";
    }
  }
  return "barPair.errorGeneric";
}

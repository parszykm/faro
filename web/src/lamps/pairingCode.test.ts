import { describe, expect, it } from "vitest";
import {
  normalizePairingCode,
  parsePairingCodeInput,
  parsePairingFragment,
} from "./pairingCode";

describe("pairingCode parser", () => {
  it("normalizes raw codes with case, hyphens, spaces, and O/I/L mappings", () => {
    expect(normalizePairingCode("7K3MQ9TX")).toBe("7K3M-Q9TX");
    expect(normalizePairingCode("7k3m-q9tx")).toBe("7K3M-Q9TX");
    expect(normalizePairingCode("  7k3m   q9tx  ")).toBe("7K3M-Q9TX");
    expect(normalizePairingCode("oOiIlL01")).toBe("0011-1101");
  });

  it("rejects wrong lengths, forbidden letter U, and invalid characters", () => {
    expect(normalizePairingCode("")).toBeNull();
    expect(normalizePairingCode("7K3MQ9T")).toBeNull();
    expect(normalizePairingCode("7K3MQ9TXA")).toBeNull();
    expect(normalizePairingCode("7K3U-Q9TX")).toBeNull();
    expect(normalizePairingCode("7K3M_Q9X")).toBeNull();
  });

  it("extracts codes from pairing links on any host or relative paths", () => {
    expect(
      parsePairingCodeInput("https://parszykm-faro.fly.dev/pair#7K3M-Q9TX"),
    ).toBe("7K3M-Q9TX");
    expect(
      parsePairingCodeInput("http://localhost:5173/pair#7k3mq9tx"),
    ).toBe("7K3M-Q9TX");
    expect(
      parsePairingCodeInput("  https://custom-domain.restaurant/pair#oOiIlL01  "),
    ).toBe("0011-1101");
    expect(parsePairingCodeInput("/pair#7K3M-Q9TX")).toBe("7K3M-Q9TX");
    expect(parsePairingCodeInput("#7K3M-Q9TX")).toBe("7K3M-Q9TX");
    expect(parsePairingCodeInput("7k3m q9tx")).toBe("7K3M-Q9TX");
  });

  it("rejects links without a valid fragment or with non-HTTP protocols", () => {
    expect(parsePairingCodeInput("https://faro.app/pair")).toBeNull();
    expect(parsePairingCodeInput("https://faro.app/pair#")).toBeNull();
    expect(parsePairingCodeInput("https://faro.app/pair#BAD")).toBeNull();
    expect(parsePairingCodeInput("ftp://faro.app/pair#7K3M-Q9TX")).toBeNull();
    expect(parsePairingCodeInput("/pair")).toBeNull();
    expect(parsePairingFragment("")).toBeNull();
    expect(parsePairingFragment("#")).toBeNull();
    expect(parsePairingFragment("#7K3U-Q9TX")).toBeNull();
  });
});

import { describe, expect, it } from "vitest";
import { gcj02ToWgs84, isInChina, wgs84ToGcj02 } from "@/components/map/coord";

describe("map coordinate conversion", () => {
  it("detects whether a coordinate is inside China", () => {
    expect(isInChina(39.9042, 116.4074)).toBe(true);
    expect(isInChina(31.2304, 121.4737)).toBe(true);
    expect(isInChina(48.8566, 2.3522)).toBe(false);
    expect(isInChina(40.7128, -74.006)).toBe(false);
  });

  it("leaves coordinates outside China unchanged", () => {
    const paris = { lat: 48.8566, lng: 2.3522 };
    const newYork = { lat: 40.7128, lng: -74.006 };
    expect(wgs84ToGcj02(paris)).toEqual(paris);
    expect(gcj02ToWgs84(paris)).toEqual(paris);
    expect(wgs84ToGcj02(newYork)).toEqual(newYork);
    expect(gcj02ToWgs84(newYork)).toEqual(newYork);
  });

  it("converts Beijing and Shanghai to GCJ-02 and back within 0.0001 degrees", () => {
    for (const point of [
      { lat: 39.9042, lng: 116.4074 },
      { lat: 31.2304, lng: 121.4737 },
    ]) {
      const gcj = wgs84ToGcj02(point);
      expect(gcj).not.toEqual(point);
      expect(Math.abs(gcj.lat - point.lat)).toBeGreaterThan(0.001);
      expect(Math.abs(gcj.lng - point.lng)).toBeGreaterThan(0.001);

      const roundTrip = gcj02ToWgs84(gcj);
      expect(Math.abs(roundTrip.lat - point.lat)).toBeLessThan(0.0001);
      expect(Math.abs(roundTrip.lng - point.lng)).toBeLessThan(0.0001);
    }
  });
});

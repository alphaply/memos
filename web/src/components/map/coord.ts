import type { MapPoint } from "./types";

const PI = Math.PI;
const A = 6378245.0;
const EE = 0.006693421622965943;

/** Whether a coordinate falls inside the area where AMap uses GCJ-02. */
export const isInChina = (lat: number, lng: number): boolean => lng >= 72.004 && lng <= 137.8347 && lat >= 0.8293 && lat <= 55.8271;

const transformLat = (x: number, y: number): number => {
  let ret = -100.0 + 2.0 * x + 3.0 * y + 0.2 * y * y + 0.1 * x * y + 0.2 * Math.sqrt(Math.abs(x));
  ret += ((20.0 * Math.sin(6.0 * x * PI) + 20.0 * Math.sin(2.0 * x * PI)) * 2.0) / 3.0;
  ret += ((20.0 * Math.sin(y * PI) + 40.0 * Math.sin((y / 3.0) * PI)) * 2.0) / 3.0;
  ret += ((160.0 * Math.sin((y / 12.0) * PI) + 320.0 * Math.sin((y * PI) / 30.0)) * 2.0) / 3.0;
  return ret;
};

const transformLng = (x: number, y: number): number => {
  let ret = 300.0 + x + 2.0 * y + 0.1 * x * x + 0.1 * x * y + 0.1 * Math.sqrt(Math.abs(x));
  ret += ((20.0 * Math.sin(6.0 * x * PI) + 20.0 * Math.sin(2.0 * x * PI)) * 2.0) / 3.0;
  ret += ((20.0 * Math.sin(x * PI) + 40.0 * Math.sin((x / 3.0) * PI)) * 2.0) / 3.0;
  ret += ((150.0 * Math.sin((x / 12.0) * PI) + 300.0 * Math.sin((x / 30.0) * PI)) * 2.0) / 3.0;
  return ret;
};

/** Converts a WGS-84 coordinate to GCJ-02, leaving coordinates outside China unchanged. */
export function wgs84ToGcj02(point: MapPoint): MapPoint {
  if (!isInChina(point.lat, point.lng)) return { ...point };
  let dLat = transformLat(point.lng - 105.0, point.lat - 35.0);
  let dLng = transformLng(point.lng - 105.0, point.lat - 35.0);
  const radLat = (point.lat / 180.0) * PI;
  let magic = Math.sin(radLat);
  magic = 1 - EE * magic * magic;
  const sqrtMagic = Math.sqrt(magic);
  dLat = (dLat * 180.0) / (((A * (1 - EE)) / (magic * sqrtMagic)) * PI);
  dLng = (dLng * 180.0) / ((A / sqrtMagic) * Math.cos(radLat) * PI);
  return { lat: point.lat + dLat, lng: point.lng + dLng };
}

/** Converts a GCJ-02 coordinate back to WGS-84, leaving coordinates outside China unchanged. */
export function gcj02ToWgs84(point: MapPoint): MapPoint {
  if (!isInChina(point.lat, point.lng)) return { ...point };
  let wgs = { ...point };
  for (let i = 0; i < 10; i++) {
    const gcj = wgs84ToGcj02(wgs);
    const dLat = gcj.lat - point.lat;
    const dLng = gcj.lng - point.lng;
    if (Math.abs(dLat) < 1e-10 && Math.abs(dLng) < 1e-10) break;
    wgs = { lat: wgs.lat - dLat, lng: wgs.lng - dLng };
  }
  return wgs;
}

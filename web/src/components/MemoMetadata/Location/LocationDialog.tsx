import { Button, Dialog, Field, Input, Textarea } from "@usememos/ui";
import { LocateFixedIcon } from "lucide-react";
import { useEffect, useState } from "react";
import type { LocationState } from "@/components/MemoEditor/edit/types/insertMenu";
import { gcj02ToWgs84 } from "@/components/map/coord";
import { LazyLocationPicker } from "@/components/map/LazyLocationPicker";
import type { MapPoint } from "@/components/map/types";
import { useAmapApiKey } from "@/components/map/useAmapApiKey";
import { useTranslate } from "@/utils/i18n";

interface LocationDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  state: LocationState;
  onPositionChange: (position: MapPoint) => void;
  onUpdateCoordinate: (type: "lat" | "lng", value: string) => void;
  onPlaceholderChange: (placeholder: string) => void;
  onCancel: () => void;
  onConfirm: () => void;
}

interface PlaceResult {
  id: string;
  name: string;
  address: string;
  location: string;
}

const AMAP_IP_ENDPOINT = "https://restapi.amap.com/v3/ip";
const AMAP_PLACE_TEXT_ENDPOINT = "https://restapi.amap.com/v3/place/text";
const SEARCH_DEBOUNCE_MS = 350;

const parseAmapIpCenter = (rectangle: unknown): MapPoint | undefined => {
  if (typeof rectangle !== "string") return undefined;
  const [southWest, northEast] = rectangle.split(";");
  if (!southWest || !northEast) return undefined;
  const [lng1, lat1] = southWest.split(",").map(Number);
  const [lng2, lat2] = northEast.split(",").map(Number);
  if (![lng1, lat1, lng2, lat2].every(Number.isFinite)) return undefined;
  return gcj02ToWgs84({ lat: (lat1 + lat2) / 2, lng: (lng1 + lng2) / 2 });
};

export const LocationDialog = ({
  open,
  onOpenChange,
  state,
  onPositionChange,
  onUpdateCoordinate,
  onPlaceholderChange,
  onCancel,
  onConfirm,
}: LocationDialogProps) => {
  const t = useTranslate();
  const amapApiKey = useAmapApiKey();
  const { placeholder, position, latInput, lngInput } = state;
  const [locating, setLocating] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [searchResults, setSearchResults] = useState<PlaceResult[]>([]);

  const locateByIp = async () => {
    if (!amapApiKey) return;
    try {
      const url = `${AMAP_IP_ENDPOINT}?key=${encodeURIComponent(amapApiKey)}`;
      const response = await fetch(url);
      if (!response.ok) return;
      const data = await response.json();
      if (data?.status !== "1") return;
      const point = parseAmapIpCenter(data.rectangle);
      if (point) onPositionChange(point);
    } catch (error) {
      console.error("Failed to locate via AMap IP geolocation:", error);
    }
  };

  const handleLocateMe = () => {
    const geolocation = typeof navigator === "undefined" ? undefined : navigator.geolocation;
    if (!geolocation) {
      void locateByIp();
      return;
    }
    setLocating(true);
    geolocation.getCurrentPosition(
      (current) => {
        setLocating(false);
        onPositionChange({ lat: current.coords.latitude, lng: current.coords.longitude });
      },
      () => {
        setLocating(false);
        void locateByIp();
      },
      { enableHighAccuracy: false, timeout: 10_000, maximumAge: 60_000 },
    );
  };

  useEffect(() => {
    const keyword = searchQuery.trim();
    if (!amapApiKey || !keyword) {
      setSearchResults([]);
      return;
    }
    let cancelled = false;
    const timeout = window.setTimeout(async () => {
      try {
        const url = `${AMAP_PLACE_TEXT_ENDPOINT}?key=${encodeURIComponent(amapApiKey)}&keywords=${encodeURIComponent(keyword)}&offset=6`;
        const response = await fetch(url);
        if (!response.ok) throw new Error(`HTTP error! status: ${response.status}`);
        const data = await response.json();
        if (cancelled) return;
        const pois = data?.status === "1" && Array.isArray(data.pois) ? data.pois : [];
        const results: PlaceResult[] = pois.flatMap((poi: unknown, index: number) => {
          if (!poi || typeof poi !== "object") return [];
          const item = poi as Record<string, unknown>;
          if (typeof item.name !== "string" || typeof item.location !== "string") return [];
          return [
            {
              id: typeof item.id === "string" && item.id ? item.id : `${item.name}-${index}`,
              name: item.name,
              address: typeof item.address === "string" ? item.address : "",
              location: item.location,
            },
          ];
        });
        setSearchResults(results);
      } catch (error) {
        console.error("Failed to search places via AMap:", error);
        if (!cancelled) setSearchResults([]);
      }
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      cancelled = true;
      window.clearTimeout(timeout);
    };
  }, [searchQuery, amapApiKey]);

  const handleSelectPlace = (place: PlaceResult) => {
    const [lngText, latText] = place.location.split(",");
    const lng = Number(lngText);
    const lat = Number(latText);
    if (!Number.isFinite(lat) || !Number.isFinite(lng)) return;
    onPositionChange(gcj02ToWgs84({ lat, lng }));
    onPlaceholderChange(place.address ? `${place.name} · ${place.address}` : place.name);
    setSearchResults([]);
  };

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Popup variant="bare" sheet={false} className="w-md">
        <Dialog.Title className="mu-visually-hidden">{t("tooltip.select-location")}</Dialog.Title>
        <Dialog.Description className="mu-visually-hidden">{t("map.location-description")}</Dialog.Description>
        <div className="flex flex-col">
          <div className="w-full h-64 overflow-hidden rounded-t-mu-md bg-mu-well/30">
            {open && <LazyLocationPicker className="h-full" latlng={position} onChange={onPositionChange} />}
          </div>
          <div className="w-full flex flex-col p-3 gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="neutral"
                size="sm"
                icon={<LocateFixedIcon className="mu-icon-sm" />}
                loading={locating}
                onClick={handleLocateMe}
              >
                {t("map.locate-me")}
              </Button>
            </div>
            {amapApiKey && (
              <div className="flex flex-col gap-1.5">
                <Input
                  aria-label={t("map.search-places")}
                  placeholder={t("map.search-places")}
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                />
                {searchResults.length > 0 && (
                  <ul className="flex flex-col overflow-hidden rounded-mu-md border border-mu-line divide-y divide-mu-line">
                    {searchResults.map((place) => (
                      <li key={place.id}>
                        <button
                          type="button"
                          className="flex w-full flex-col items-start gap-0.5 border border-transparent px-2.5 py-2 text-start mu-focus hover:bg-mu-well/60"
                          onClick={() => handleSelectPlace(place)}
                        >
                          <span className="mu-label">{place.name}</span>
                          {place.address && <span className="mu-caption text-mu-text-secondary">{place.address}</span>}
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
            <div className="grid grid-cols-2 gap-3">
              <Field.Root>
                <Field.Label>{t("map.latitude")}</Field.Label>
                <Input
                  id="memo-location-lat"
                  type="number"
                  step="any"
                  min="-90"
                  max="90"
                  value={latInput}
                  onChange={(e) => onUpdateCoordinate("lat", e.target.value)}
                />
              </Field.Root>
              <Field.Root>
                <Field.Label>{t("map.longitude")}</Field.Label>
                <Input
                  id="memo-location-lng"
                  type="number"
                  step="any"
                  min="-180"
                  max="180"
                  value={lngInput}
                  onChange={(e) => onUpdateCoordinate("lng", e.target.value)}
                />
              </Field.Root>
            </div>
            <Field.Root>
              <Field.Label>{t("tooltip.select-location")}</Field.Label>
              <Textarea
                id="memo-location-placeholder"
                placeholder={t("map.place-placeholder")}
                value={placeholder}
                disabled={!position}
                onChange={(e) => onPlaceholderChange(e.target.value)}
                className="min-h-16"
              />
            </Field.Root>
            <div className="w-full flex items-center justify-end gap-2">
              <Button variant="ghost" onClick={onCancel}>
                {t("common.close")}
              </Button>
              <Button variant="primary" onClick={onConfirm} disabled={!position || placeholder.trim().length === 0}>
                {t("common.confirm")}
              </Button>
            </div>
          </div>
        </div>
      </Dialog.Popup>
    </Dialog.Root>
  );
};

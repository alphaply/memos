import L, { LatLng } from "leaflet";
import "leaflet/dist/leaflet.css";
import { ExternalLinkIcon, MinusIcon, PlusIcon } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { MapContainer, Marker, useMap, useMapEvents } from "react-leaflet";
import { cn } from "@/lib/utils";
import { useTranslate } from "@/utils/i18n";
import { BasemapLayer } from "./BasemapLayer";
import { gcj02ToWgs84, wgs84ToGcj02 } from "./coord";
import { defaultMarkerIcon, MinimalAttributionControl } from "./map-utils";
import type { MapPoint } from "./types";
import { useAmapApiKey } from "./useAmapApiKey";

const toLatLng = (point: MapPoint): LatLng => new LatLng(point.lat, point.lng);
const fromLatLng = (latlng: LatLng): MapPoint => ({ lat: latlng.lat, lng: latlng.lng });

interface LocationMarkerProps {
  position: LatLng | undefined;
  onChange: (position: MapPoint) => void;
  toMapPoint: (latlng: LatLng) => MapPoint;
  readonly?: boolean;
}

const LocationMarker = ({ position: initialPosition, onChange, toMapPoint, readonly: readOnly }: LocationMarkerProps) => {
  const [position, setPosition] = useState(initialPosition);

  const map = useMapEvents({
    click(e) {
      if (readOnly) {
        return;
      }

      setPosition(e.latlng);
      onChange(toMapPoint(e.latlng));
    },
  });

  useEffect(() => {
    if (initialPosition) {
      setPosition(initialPosition);
      map.setView(initialPosition);
    } else {
      setPosition(undefined);
    }
  }, [initialPosition, map]);

  return position === undefined ? null : (
    <Marker position={position} icon={defaultMarkerIcon} interactive={false} keyboard={false}></Marker>
  );
};

// Reusable glass-style button component
interface GlassButtonProps {
  icon: ReactNode;
  onClick: () => void;
  ariaLabel: string;
  title: string;
}

const GlassButton = ({ icon, onClick, ariaLabel, title }: GlassButtonProps) => {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={ariaLabel}
      title={title}
      className={cn(
        "inline-flex items-center justify-center h-8 w-8 rounded-mu-lg",
        "border border-mu-line/80 bg-mu-canvas/88 text-mu-text backdrop-blur-md",
        "hover:scale-105 hover:bg-mu-canvas active:scale-95",
        "mu-focus focus-visible:border-mu-focus",
      )}
    >
      {icon}
    </button>
  );
};

// Container for all map control buttons
interface ControlButtonsProps {
  position: MapPoint | undefined;
  onZoomIn: () => void;
  onZoomOut: () => void;
  onOpenExternalMaps: () => void;
  amap: boolean;
}

const ControlButtons = ({ position, onZoomIn, onZoomOut, onOpenExternalMaps, amap }: ControlButtonsProps) => {
  const t = useTranslate();
  const externalMapsLabel = amap ? t("map.open-in-amap") : t("map.open-in-google-maps");
  return (
    <div className="flex flex-col gap-1.5">
      {position && (
        <GlassButton
          icon={<ExternalLinkIcon size={16} className="text-mu-text" />}
          onClick={onOpenExternalMaps}
          ariaLabel={externalMapsLabel}
          title={externalMapsLabel}
        />
      )}
      <GlassButton
        icon={<PlusIcon size={16} className="text-mu-text" />}
        onClick={onZoomIn}
        ariaLabel={t("map.zoom-in")}
        title={t("map.zoom-in")}
      />
      <GlassButton
        icon={<MinusIcon size={16} className="text-mu-text" />}
        onClick={onZoomOut}
        ariaLabel={t("map.zoom-out")}
        title={t("map.zoom-out")}
      />
    </div>
  );
};

// Custom Leaflet Control class
class MapControlsContainer extends L.Control {
  private container: HTMLDivElement | undefined = undefined;

  onAdd() {
    this.container = L.DomUtil.create("div", "");
    this.container.style.pointerEvents = "auto";

    // Prevent map interactions when clicking controls
    L.DomEvent.disableClickPropagation(this.container);
    L.DomEvent.disableScrollPropagation(this.container);

    return this.container;
  }

  onRemove() {
    this.container = undefined;
  }

  getContainer() {
    return this.container;
  }
}

interface MapControlsProps {
  position: MapPoint | undefined;
  amap: boolean;
}

const MapControls = ({ position, amap }: MapControlsProps) => {
  const map = useMap();
  const controlRef = useRef<MapControlsContainer | null>(null);
  const [container, setContainer] = useState<HTMLDivElement | null>(null);

  const handleOpenExternalMaps = () => {
    if (!position) return;
    const url = amap
      ? `https://uri.amap.com/marker?position=${wgs84ToGcj02(position).lng},${wgs84ToGcj02(position).lat}`
      : `https://www.google.com/maps?q=${position.lat},${position.lng}`;
    window.open(url, "_blank", "noopener,noreferrer");
  };

  const handleZoomIn = () => {
    map.zoomIn();
  };

  const handleZoomOut = () => {
    map.zoomOut();
  };

  useEffect(() => {
    // Create custom Leaflet control
    const control = new MapControlsContainer({ position: "topright" });
    controlRef.current = control;
    control.addTo(map);
    setContainer(control.getContainer() ?? null);

    return () => {
      if (controlRef.current) {
        controlRef.current.remove();
        controlRef.current = null;
      }
      setContainer(null);
    };
  }, [map]);

  if (!container) {
    return null;
  }

  return createPortal(
    <ControlButtons
      position={position}
      onZoomIn={handleZoomIn}
      onZoomOut={handleZoomOut}
      onOpenExternalMaps={handleOpenExternalMaps}
      amap={amap}
    />,
    container,
  );
};

const MapCleanup = () => {
  const map = useMap();

  useEffect(() => {
    return () => {
      // Cleanup map instance when component unmounts
      setTimeout(() => {
        if (map) {
          try {
            map.remove();
          } catch {
            // Ignore errors during cleanup
          }
        }
      }, 0);
    };
  }, [map]);

  return null;
};

interface LocationPickerProps {
  readonly?: boolean;
  latlng?: MapPoint;
  onChange?: (position: MapPoint) => void;
  className?: string;
}

const DEFAULT_CENTER: MapPoint = { lat: 48.8584, lng: 2.2945 };
const AMAP_DEFAULT_CENTER: MapPoint = { lat: 39.9042, lng: 116.4074 };
const noopOnLocationChange = () => {};

const LocationPicker = ({ readonly: readOnly = false, latlng, onChange = noopOnLocationChange, className }: LocationPickerProps) => {
  const amapApiKey = useAmapApiKey();
  const amap = amapApiKey.length > 0;
  const mapCenter = useMemo(() => {
    if (latlng) {
      return toLatLng(amap ? wgs84ToGcj02(latlng) : latlng);
    }
    return toLatLng(amap ? AMAP_DEFAULT_CENTER : DEFAULT_CENTER);
  }, [latlng?.lat, latlng?.lng, amap]);
  const markerPosition = latlng ? mapCenter : undefined;
  const toMapPoint = useCallback(
    (latLng: LatLng): MapPoint => {
      const point = fromLatLng(latLng);
      return amap ? gcj02ToWgs84(point) : point;
    },
    [amap],
  );
  const t = useTranslate();
  const statusLabel = latlng ? t("common.selected-location") : t("common.choose-location");

  return (
    <div
      className={cn(
        "memo-location-map relative isolate h-72 w-full overflow-hidden rounded-mu-xl border border-mu-line bg-mu-canvas ",
        className,
      )}
    >
      <MapContainer
        className="map-attribution-minimal h-full w-full !bg-mu-well"
        center={mapCenter}
        zoom={13}
        scrollWheelZoom={false}
        zoomControl={false}
        attributionControl={false}
      >
        <MinimalAttributionControl />
        <BasemapLayer />
        <LocationMarker position={markerPosition} toMapPoint={toMapPoint} readonly={readOnly} onChange={onChange} />
        <MapControls position={latlng} amap={amap} />
        <MapCleanup />
      </MapContainer>

      {!readOnly && (
        <div className="pointer-events-none absolute left-3 top-3 z-[450] flex items-center gap-2">
          <div className="rounded-full border border-mu-line bg-mu-canvas/92 px-2.5 py-1 mu-label-sm tracking-[0.02em] text-mu-text/80 backdrop-blur-sm">
            {statusLabel}
          </div>
        </div>
      )}
    </div>
  );
};

export default LocationPicker;

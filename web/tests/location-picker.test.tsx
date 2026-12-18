import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { wgs84ToGcj02 } from "@/components/map/coord";
import LocationPicker from "@/components/map/LocationPicker";

const mocks = vi.hoisted(() => ({
  instance: { generalSetting: {} as { amapApiKey?: string } },
}));

const setView = vi.fn();
const zoomIn = vi.fn();
const zoomOut = vi.fn();
const eventMap = { setView };
const controlMap = { zoomIn, zoomOut };

vi.mock("leaflet", () => {
  class LatLng {
    lat: number;
    lng: number;

    constructor(lat: number, lng: number) {
      this.lat = lat;
      this.lng = lng;
    }
  }

  class Control {
    addTo() {
      return this;
    }

    remove() {}
  }

  return {
    default: {
      Control,
      DomUtil: {
        create: () => ({ style: {} }),
      },
      DomEvent: {
        disableClickPropagation: () => {},
        disableScrollPropagation: () => {},
      },
    },
    LatLng,
  };
});

vi.mock("react-leaflet", () => ({
  MapContainer: ({ children, attributionControl }: { children: ReactNode; attributionControl?: boolean }) => (
    <div data-testid="map" data-attribution-control={attributionControl}>
      {children}
    </div>
  ),
  Marker: ({ position, interactive, keyboard }: { position: { lat: number; lng: number }; interactive?: boolean; keyboard?: boolean }) => (
    <div data-testid="marker" data-interactive={interactive} data-keyboard={keyboard}>
      {`${position.lat},${position.lng}`}
    </div>
  ),
  useMap: () => controlMap,
  useMapEvents: () => eventMap,
}));

vi.mock("@/components/map/map-utils", () => ({
  defaultMarkerIcon: {},
  MinimalAttributionControl: () => <div data-testid="attribution" />,
}));

vi.mock("@/utils/i18n", () => ({ useTranslate: () => (key: string) => key }));
vi.mock("@/contexts/InstanceContext", () => ({ useInstance: () => mocks.instance }));
vi.mock("@/components/map/BasemapLayer", () => ({ BasemapLayer: () => <div data-testid="map-layer" /> }));

describe("LocationPicker", () => {
  it("uses the explicit minimal attribution control", () => {
    const { getByTestId } = render(<LocationPicker />);

    expect(getByTestId("map")).toHaveAttribute("data-attribution-control", "false");
    expect(getByTestId("attribution")).toBeInTheDocument();
    expect(getByTestId("map-layer")).toBeInTheDocument();
  });

  it("does not recenter when rerendered with the same coordinates", () => {
    const { rerender } = render(<LocationPicker latlng={{ lat: 1, lng: 2 }} />);

    expect(setView).toHaveBeenCalledTimes(1);

    rerender(<LocationPicker latlng={{ lat: 1, lng: 2 }} />);

    expect(setView).toHaveBeenCalledTimes(1);

    rerender(<LocationPicker latlng={{ lat: 3, lng: 4 }} />);

    expect(setView).toHaveBeenCalledTimes(2);
  });

  it("does not show a fake marker at the default map center", () => {
    const { queryByTestId, rerender, getByTestId } = render(<LocationPicker />);

    expect(queryByTestId("marker")).not.toBeInTheDocument();

    rerender(<LocationPicker latlng={{ lat: 1, lng: 2 }} />);

    expect(getByTestId("marker")).toHaveTextContent("1,2");
    expect(getByTestId("marker")).toHaveAttribute("data-interactive", "false");
    expect(getByTestId("marker")).toHaveAttribute("data-keyboard", "false");
  });

  it("shows the GCJ-02 marker position in AMap mode while keeping WGS-84 input", () => {
    mocks.instance.generalSetting = { amapApiKey: "test-key" };
    const wgs84 = { lat: 39.9042, lng: 116.4074 };
    const gcj02 = wgs84ToGcj02(wgs84);
    const view = render(<LocationPicker latlng={wgs84} />);

    expect(view.getByTestId("marker")).toHaveTextContent(`${gcj02.lat},${gcj02.lng}`);
    expect(view.getByTestId("marker")).not.toHaveTextContent("39.9042,116.4074");

    view.unmount();
    mocks.instance.generalSetting = {};
  });
});

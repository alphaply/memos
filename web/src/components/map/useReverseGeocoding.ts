import { useQuery } from "@tanstack/react-query";
import { wgs84ToGcj02 } from "./coord";
import { useAmapApiKey } from "./useAmapApiKey";

const GEOCODING = {
  endpoint: "https://nominatim.openstreetmap.org/reverse",
  userAgent: "Memos/1.0 (https://github.com/usememos/memos)",
  format: "json",
} as const;

const AMAP_GEOCODING_ENDPOINT = "https://restapi.amap.com/v3/geocode/regeo";

export const useReverseGeocoding = (lat: number | undefined, lng: number | undefined) => {
  const amapApiKey = useAmapApiKey();
  return useQuery({
    queryKey: ["geocoding", lat, lng, amapApiKey],
    queryFn: async () => {
      const coordString = `${lat?.toFixed(6)}, ${lng?.toFixed(6)}`;
      if (lat === undefined || lng === undefined) return "";

      if (amapApiKey) {
        try {
          const gcj = wgs84ToGcj02({ lat, lng });
          const url = `${AMAP_GEOCODING_ENDPOINT}?key=${encodeURIComponent(amapApiKey)}&location=${gcj.lng.toFixed(6)},${gcj.lat.toFixed(6)}&extensions=base`;
          const response = await fetch(url);
          if (response.ok) {
            const data = await response.json();
            if (data?.status === "1" && data.regeocode?.formatted_address) {
              return data.regeocode.formatted_address as string;
            }
          }
        } catch (error) {
          console.error("Failed to fetch AMap reverse geocoding data:", error);
        }
      }

      try {
        const url = `${GEOCODING.endpoint}?lat=${lat}&lon=${lng}&format=${GEOCODING.format}`;
        const response = await fetch(url, {
          headers: {
            "User-Agent": GEOCODING.userAgent,
            Accept: "application/json",
          },
        });

        if (!response.ok) {
          throw new Error(`HTTP error! status: ${response.status}`);
        }

        const data = await response.json();
        return (data?.display_name as string) || coordString;
      } catch (error) {
        console.error("Failed to fetch reverse geocoding data:", error);
        return coordString;
      }
    },
    enabled: lat !== undefined && lng !== undefined,
    staleTime: Infinity,
  });
};

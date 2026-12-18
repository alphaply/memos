import { useInstance } from "@/contexts/InstanceContext";

/** The configured AMap Web Service API key, or an empty string when AMap mode is off. */
export function useAmapApiKey(): string {
  const { generalSetting } = useInstance();
  return generalSetting?.amapApiKey?.trim() ?? "";
}

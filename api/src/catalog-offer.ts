import type { CatalogOffer } from "@woofx3/api/webhooks";
import type { Offer } from "@woofx3/db/module_offer.pb";

/**
 * A stored offer as clients see it. The empty column defaults mean the module
 * declared nothing, so those fields are left out.
 */
export function catalogOffer(offer: Partial<Offer> | undefined): CatalogOffer {
  const fields: CatalogOffer = {};
  if (offer?.notOffered) {
    fields.category = false;
  } else if (offer?.category) {
    fields.category = offer.category;
  }
  if (offer?.inCategory) {
    fields.inCategory = true;
  }
  if (offer?.icon) {
    fields.icon = offer.icon;
  }
  if (offer?.label) {
    fields.label = offer.label;
  }
  return fields;
}

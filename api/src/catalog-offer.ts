import type { CatalogOffer } from "@woofx3/api/webhooks";
import type { Offer } from "@woofx3/db/module_offer.pb";

/**
 * A stored offer as clients see it. The empty column defaults mean the module
 * declared nothing, so those fields are left out.
 */
export function catalogOffer(offer: Partial<Offer> | undefined): CatalogOffer {
  const fields: CatalogOffer = {};
  if (offer?.category) {
    fields.category = offer.category;
  }
  if (offer?.resourceKind) {
    fields.resourceKind = offer.resourceKind;
  }
  if (offer?.internal) {
    fields.internal = true;
  }
  if (offer?.lookup) {
    fields.lookup = true;
  }
  if (offer?.alsoOutsideApp) {
    fields.alsoOutsideApp = true;
  }
  if (offer?.icon) {
    fields.icon = offer.icon;
  }
  if (offer?.label) {
    fields.label = offer.label;
  }
  return fields;
}

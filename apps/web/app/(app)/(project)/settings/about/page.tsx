import { redirect } from "next/navigation";

// Keep legacy bookmarks working without exposing the product About page.
export default function Page() {
  redirect("/settings/general");
}

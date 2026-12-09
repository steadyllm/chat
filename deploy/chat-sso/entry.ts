import { DEFAULT_AUTH_NEXT_PATH } from "../../apps/web/shared/auth/local-path";
import { beginProviderAuthorization } from "../../apps/web/shared/auth/provider-bridge";

void beginProviderAuthorization({
  slug: "steadyllm",
  intent: "login",
  next: DEFAULT_AUTH_NEXT_PATH,
}).catch(() => {
  const status = document.getElementById("login-status");
  if (status) status.textContent = "暂时无法自动登录 Chat。";
  document.getElementById("manual-login")?.removeAttribute("hidden");
});

package com.steadyllm.chat;

import com.getcapacitor.BridgeActivity;

/** Plugins only the direct (self-hosted APK) flavor ships. */
final class DistributionPlugins {

    private DistributionPlugins() {}

    static void register(BridgeActivity activity) {
        activity.registerPlugin(AppUpdaterPlugin.class);
    }
}

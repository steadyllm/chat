package com.steadyllm.chat;

import android.os.Bundle;
import androidx.activity.EdgeToEdge;
import com.getcapacitor.BridgeActivity;

public class MainActivity extends BridgeActivity {

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        registerPlugin(AuthSessionPlugin.class);
        DistributionPlugins.register(this);
        super.onCreate(savedInstanceState);
        EdgeToEdge.enable(this);
        bridge.setWebViewClient(new NextExportWebViewClient(bridge, getAssets()));
    }
}

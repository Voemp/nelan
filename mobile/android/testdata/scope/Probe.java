package nelan.fixture;

import android.app.Activity;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.widget.TextView;
import java.io.DataInputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.util.Arrays;

// Standalone test-only APK. Build twice with separate application IDs. Only the
// selected UID can see a VPN in this offline emulator. Never fall back to the
// system's default network or accept a host, port or payload from the caller.
public final class Probe extends Activity implements Runnable {
    private TextView status;
    private static final int TIMEOUT = 4000;
    private static final byte[] PAYLOAD = {78, 69, 76, 65, 78, 1, 0, 90};

    @Override public void onCreate(Bundle b) {
        super.onCreate(b);
        status = new TextView(this);
        setContentView(status);
        status.setText("CHECKING");
        new Thread(this, "nelan-fixture").start();
    }

    private String check() throws Exception {
        if (!"ranchu".equals(Build.HARDWARE) ||
            Settings.Global.getInt(getContentResolver(), Settings.Global.AIRPLANE_MODE_ON, 0) != 1)
            return "NOT AN OFFLINE EMULATOR";

        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        Network net = manager.getActiveNetwork();
        if (net == null) return "NO DEFAULT NETWORK";
        NetworkCapabilities caps = manager.getNetworkCapabilities(net);
        if (caps == null || !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN))
            return "NO VPN";
        LinkProperties links = manager.getLinkProperties(net);
        if (links == null || !"tun0".equals(links.getInterfaceName()) ||
            links.getDnsServers().size() != 1 ||
            !"198.18.0.2".equals(links.getDnsServers().get(0).getHostAddress()))
            return "UNEXPECTED TUNNEL";
        InetAddress addr = null;
        for (InetAddress answer : net.getAllByName("echo.test")) {
            if (answer instanceof Inet4Address && answer.getHostAddress().startsWith("198.18.") &&
                !answer.getHostAddress().matches("198\\.18\\.0\\.[0-3]")) addr = answer;
        }
        if (addr == null) return "NO VIRTUAL A RECORD";

        InetAddress loop = InetAddress.getByName("127.0.0.1");
        byte[] got = new byte[PAYLOAD.length];
        try (ServerSocket echo = new ServerSocket(0, 1, loop);
             Socket src = net.getSocketFactory().createSocket()) {
            echo.setSoTimeout(TIMEOUT);
            src.setSoTimeout(TIMEOUT);
            src.connect(new InetSocketAddress(addr, echo.getLocalPort()), TIMEOUT);
            src.getOutputStream().write(PAYLOAD);
            try (Socket incoming = echo.accept()) {
                incoming.setSoTimeout(TIMEOUT);
                new DataInputStream(incoming.getInputStream()).readFully(got);
                incoming.getOutputStream().write(got);
            }
            new DataInputStream(src.getInputStream()).readFully(got);
            if (!Arrays.equals(got, PAYLOAD)) return "TCP PAYLOAD MISMATCH";
        }
        try (DatagramSocket echo = new DatagramSocket(0, loop);
             DatagramSocket src = new DatagramSocket()) {
            echo.setSoTimeout(TIMEOUT);
            src.setSoTimeout(TIMEOUT);
            net.bindSocket(src);
            src.connect(addr, echo.getLocalPort());
            src.send(new DatagramPacket(PAYLOAD, PAYLOAD.length));
            DatagramPacket incoming = new DatagramPacket(got, got.length);
            echo.receive(incoming);
            echo.send(incoming);
            Arrays.fill(got, (byte)0);
            DatagramPacket reply = new DatagramPacket(got, got.length);
            src.receive(reply);
            if (reply.getLength() != PAYLOAD.length || !Arrays.equals(got, PAYLOAD))
                return "UDP PAYLOAD MISMATCH";
        }
        return "VERIFIED DNS TCP UDP";
    }

    @Override public void run() {
        String result;
        try {
            result = check();
        } catch (Exception e) {
            result = "FAILED " + e.getClass().getSimpleName();
        }
        String text = getPackageName() + " " + result;
        runOnUiThread(() -> status.setText(text));
    }
}

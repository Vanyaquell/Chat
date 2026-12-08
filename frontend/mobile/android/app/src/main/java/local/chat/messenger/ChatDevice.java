package local.chat.messenger;

import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.Uri;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;

import androidx.activity.result.ActivityResult;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.ActivityCallback;
import com.getcapacitor.annotation.CapacitorPlugin;

import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

@CapacitorPlugin(name = "ChatDevice")
public class ChatDevice extends Plugin {
    private static final String ALIAS = "chat-session-key";
    private static final int MAX_BYTES = 50 * 1024 * 1024;
    private static final String TOKEN = "encrypted-token";
    private static final String IV = "iv";

    private SharedPreferences session() {
        return getContext().getSharedPreferences("chat-session", Context.MODE_PRIVATE);
    }

    private SecretKey key() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (store.containsAlias(ALIAS)) return (SecretKey) store.getKey(ALIAS, null);
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build());
        return generator.generateKey();
    }

    @PluginMethod public void readToken(PluginCall call) {
        JSObject result = new JSObject();
        String encrypted = session().getString(TOKEN, null);
        String iv = session().getString(IV, null);
        if (encrypted == null || iv == null) { call.resolve(result); return; }
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, key(), new GCMParameterSpec(128, Base64.decode(iv, Base64.NO_WRAP)));
            byte[] plaintext = cipher.doFinal(Base64.decode(encrypted, Base64.NO_WRAP));
            result.put("token", new String(plaintext, StandardCharsets.UTF_8));
            call.resolve(result);
        } catch (Exception ex) {
            session().edit().clear().apply();
            call.resolve(result);
        }
    }

    @PluginMethod public void writeToken(PluginCall call) {
        String token = call.getString("token", "");
        if (!token.matches("[A-Za-z0-9_-]{43}")) { call.reject("Недопустимая сессия"); return; }
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key());
            byte[] encrypted = cipher.doFinal(token.getBytes(StandardCharsets.UTF_8));
            boolean stored = session().edit()
                .putString(TOKEN, Base64.encodeToString(encrypted, Base64.NO_WRAP))
                .putString(IV, Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP)).commit();
            if (stored) call.resolve();
            else call.reject("Не удалось сохранить сессию");
        } catch (Exception ex) { call.reject("Не удалось сохранить сессию"); }
    }

    @PluginMethod public void clearToken(PluginCall call) {
        if (session().edit().clear().commit()) call.resolve();
        else call.reject("Не удалось удалить сессию");
    }

    @PluginMethod public void copyInviteLink(PluginCall call) {
        String link = call.getString("link", "");
        Uri url = Uri.parse(link);
        String fragment = url.getEncodedFragment();
        if (!"https".equals(url.getScheme()) || url.getHost() == null ||
            url.getUserInfo() != null || !"/".equals(url.getPath()) || url.getQuery() != null ||
            fragment == null || !fragment.matches("invite=[A-Za-z0-9_-]{43}")) {
            call.reject("Недопустимая ссылка приглашения");
            return;
        }
        getActivity().runOnUiThread(() -> {
            try {
                ClipboardManager clipboard = getContext().getSystemService(ClipboardManager.class);
                clipboard.setPrimaryClip(ClipData.newPlainText("Приглашение в Чат", link));
                call.resolve();
            } catch (RuntimeException ex) { call.reject("Не удалось скопировать ссылку"); }
        });
    }

    @PluginMethod public void saveFile(PluginCall call) {
        String name = call.getString("name", "attachment");
        String mime = call.getString("mime", "");
        String data = call.getString("data", "");
        if (data.isEmpty() || data.length() > 69905068 ||
            !mime.matches("image/(jpeg|png|webp|gif)|application/(pdf|ogg|vnd[.]openxmlformats-officedocument[.][a-z]+[.][a-z]+)|text/plain|audio/[a-z0-9.+-]+|video/[a-z0-9.+-]+")) {
            call.reject("Недопустимое вложение");
            return;
        }
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT);
        intent.setType(mime);
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        intent.putExtra(Intent.EXTRA_TITLE, name);
        try { startActivityForResult(call, intent, "writeDocument"); }
        catch (Exception ex) { call.reject("Не удалось открыть диалог сохранения"); }
    }

    @ActivityCallback private void writeDocument(PluginCall call, ActivityResult result) {
        if (call == null) return;
        if (result.getResultCode() != Activity.RESULT_OK || result.getData() == null) {
            call.resolve(new JSObject().put("saved", false));
            return;
        }
        Uri location = result.getData().getData();
        execute(() -> {
            try {
                byte[] content = Base64.decode(call.getString("data", ""), Base64.DEFAULT);
                if (content.length == 0 || content.length > MAX_BYTES || location == null) throw new IllegalArgumentException();
                try (OutputStream output = getContext().getContentResolver().openOutputStream(location, "w")) {
                    if (output == null) throw new IllegalStateException();
                    output.write(content);
                }
                call.resolve(new JSObject().put("saved", true));
            } catch (Exception ex) { call.reject("Не удалось сохранить файл"); }
        });
    }
}

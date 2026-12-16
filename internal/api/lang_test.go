package api

import "testing"

func TestReplyLanguage(t *testing.T) {
	cases := map[string]string{
		"你好，你们滑移装载机先导手柄的额定压力是多少？":                                                              "Chinese",
		"Hola, ¿cuál es la presión máxima de su joystick piloto para minicargadora?":           "Spanish",
		"Guten Tag, wie hoch ist der Nenndurchfluss Ihres Bagger-Joysticks und was kostet er?": "German",
		"Bonjour, quel est le prix pour 100 pièces ? Merci":                                    "French",
		"Olá, qual é o preço para 100 peças? Obrigado":                                         "Portuguese",
		"Здравствуйте, какая цена?":                                                            "Russian",
		"Hi, what's the maximum pressure of your skid steer loader pilot joystick?":            "",
		"Please quote 200 pcs of model DL-6060":                                                "",
		"OK":                                                                                   "",
	}
	for msg, want := range cases {
		if got := replyLanguage(msg); got != want {
			t.Errorf("replyLanguage(%q) = %q, want %q", msg, got, want)
		}
	}
}
